package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/pgadmin"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	pgServersPath = azfake.GroupPath + "/providers/Microsoft.DBforPostgreSQL/flexibleServers"
	pgHost        = "dev-psql.postgres.database.azure.com"
	agentOID      = "6b1f0c1e-0000-4000-8000-00000000a6e7"
	notesOID      = "11111111-2222-4333-8444-555555555555"
)

type fakeDB struct {
	host, user string
	created    map[string]bool
	calls      []string
	attached   map[string]string
	roles      map[string]map[string]string
	oids       map[string]string
	err        error
	dropErr    error
	down       error
	people     *fakePeople
	foreign    string
	open       []pgadmin.Connection
	left       string
}

func (f *fakeDB) Use(ctx context.Context, db string) (pgadmin.Use, error) {
	if db == f.foreign {
		return pgadmin.Use{}, pgadmin.ErrNotMade
	}
	m, err := f.Members(ctx, db)
	return pgadmin.Use{Members: m, Connections: f.open}, err
}

func (f *fakeDB) Delete(ctx context.Context, db string, allow func(pgadmin.Use) error) (pgadmin.Use, string, error) {
	u, err := f.Use(ctx, db)
	if err == nil {
		err = allow(u)
	}
	if err == nil {
		f.calls = append(f.calls, "delete "+db)
		err = f.err
	}
	if err != nil {
		return u, "", err
	}
	delete(f.created, db)
	return u, f.left, nil
}

func (f *fakeDB) Create(_ context.Context, db string) (bool, error) {
	f.calls = append(f.calls, "create "+db)
	if f.err != nil {
		return false, f.err
	}
	was := f.created[db]
	f.created[db] = true
	return !was, nil
}

func (f *fakeDB) Grant(_ context.Context, db string, p pgadmin.Principal, role string) error {
	if f.down != nil {
		return f.down
	}
	f.calls = append(f.calls, "attach "+db+" "+p.Name+" "+p.ObjectID+" "+p.Type+" "+role)
	if f.err != nil {
		return f.err
	}
	if !f.created[db] {
		return pgadmin.ErrNoDatabase
	}
	if old := f.oids[p.Name]; p.Type == pgadmin.Service && old != "" && old != p.ObjectID {
		if f.dropErr != nil {
			return f.dropErr
		}
		f.forget(p.Name)
	}
	f.oids[p.Name] = p.ObjectID
	f.attached[p.Name] = db
	if f.roles[db] == nil {
		f.roles[db] = map[string]string{}
	}
	f.roles[db][p.Name] = role
	return nil
}

func (f *fakeDB) Revoke(_ context.Context, db, principal string) (bool, error) {
	if f.down != nil {
		return false, f.down
	}
	f.calls = append(f.calls, "detach "+db+" "+principal)
	held := f.attached[principal] == db || f.roles[db][principal] != ""
	delete(f.attached, principal)
	delete(f.roles[db], principal)
	return held, f.err
}

func (f *fakeDB) Owner(_ context.Context, role string) (string, error) {
	return f.oids[role], f.down
}

func (f *fakeDB) forget(role string) {
	delete(f.oids, role)
	delete(f.attached, role)
	for _, members := range f.roles {
		delete(members, role)
	}
}

func (f *fakeDB) Drop(_ context.Context, role, objectID string) (bool, error) {
	if f.down != nil {
		return false, f.down
	}
	f.calls = append(f.calls, "drop "+role+" "+objectID)
	if f.err != nil {
		return false, f.err
	}
	if f.oids[role] == "" || f.oids[role] != objectID {
		return false, nil
	}
	if f.dropErr != nil {
		return false, f.dropErr
	}
	f.forget(role)
	return true, nil
}

func (f *fakeDB) Members(_ context.Context, db string) ([]pgadmin.Member, error) {
	if f.down != nil {
		return nil, f.down
	}
	if !f.created[db] {
		return nil, pgadmin.ErrNoDatabase
	}
	out := []pgadmin.Member{}
	for name, role := range f.roles[db] {
		out = append(out, pgadmin.Member{Name: name, Role: role})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func tokenWithOID(oid string) string {
	payload, _ := json.Marshal(map[string]string{"oid": oid, "aud": "https://ossrdbms-aad.database.windows.net"})
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func newDBAPI(t *testing.T, opts ...func(*Server)) (*apiEnv, *azfake.Server, *fakeDB) {
	fdb := &fakeDB{created: map[string]bool{}, attached: map[string]string{}, roles: map[string]map[string]string{}, oids: map[string]string{}, people: newFakePeople(t)}
	withPG := func(s *Server) {
		s.Entra.Graph = Graph{URL: fdb.people.srv.URL, Tokens: staticTokens("graph-tok"), HTTP: fdb.people.srv.Client()}
		s.Postgres = Postgres{PeopleDomain: testDomain, Tokens: staticTokens(tokenWithOID(agentOID)), Open: func(host, user string, _ auth.TokenSource) DBAdmin {
			fdb.host, fdb.user = host, user
			return fdb
		}}
	}
	e, az := newDeployAPI(t, "shipelle", append([]func(*Server){withPG}, opts...)...)
	az.ARM[pgServersPath] = `{"value":[{"name":"dev-psql","properties":{"fullyQualifiedDomainName":"` + pgHost + `"}}]}`
	az.ARM[pgServersPath+"/dev-psql/administrators"] = `{"value":[
		{"name":"00000000-0000-0000-0000-0000000000aa","properties":{"principalType":"Group","principalName":"state-admins","objectId":"00000000-0000-0000-0000-0000000000aa"}},
		{"name":"` + agentOID + `","properties":{"principalType":"ServicePrincipal","principalName":"dev-shipelle-agent","objectId":"` + agentOID + `"}}]}`
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"Environment":"dev","App":"notes","ManagedBy":"shipelle","Access":"private"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"` + notesOID + `"},"properties":{"template":{"containers":[{"name":"notes","image":"exampleregistry.azurecr.io/apps/notes:v0.2.0","env":[{"name":"MODE","value":"dev"},{"name":"PGHOST","value":"stale"},{"name":"API_KEY","secretRef":"api-key"}]}],"scale":{"minReplicas":0,"maxReplicas":1}}}}`
	return e, az, fdb
}

func dbWrite(t *testing.T, az *azfake.Server) map[string]any {
	t.Helper()
	w := az.Writes()
	if len(w) != 1 || w[0].Method != "PATCH" || w[0].Path != appsPath+"notes" {
		t.Fatalf("writes: %+v", w)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(w[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func envOf(body map[string]any) map[string]map[string]any {
	c := body["properties"].(map[string]any)["template"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	out := map[string]map[string]any{}
	for _, e := range c["env"].([]any) {
		m := e.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func TestDatabaseCreate(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/databases/notes", tok, "")
	if code != 200 || !strings.Contains(body, `"created":true`) || !strings.Contains(body, `"server":"dev-psql"`) {
		t.Fatalf("create: %d %s", code, body)
	}
	if fdb.host != pgHost || fdb.user != "dev-shipelle-agent" {
		t.Fatalf("connected to %s as %s: the server's FQDN as the admin entry for the shipelle server's own oid", fdb.host, fdb.user)
	}
	if code, body := e.call(t, "POST", "/v1/databases/notes", tok, ""); code != 200 || !strings.Contains(body, `"created":false`) {
		t.Fatalf("again: %d %s", code, body)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("ARM written by db create: %+v", az.Writes())
	}
	if !strings.Contains(e.logs.String(), `"msg":"db.create","caller":"dev@example.com"`) || !strings.Contains(e.logs.String(), `"database":"notes"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
	if strings.Contains(e.logs.String(), tokenWithOID(agentOID)) {
		t.Fatal("the Postgres token is logged")
	}
}

func TestDatabaseCreateRefuses(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	tok := e.is.sign("k1", claims(nil))
	for _, bad := range []string{"Notes", "postgres", "azure_sys", "template1", "p", "notes-db"} {
		if code, body := e.call(t, "POST", "/v1/databases/"+bad, tok, ""); code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/databases/notes", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if code, _ := e.call(t, "POST", "/v1/databases/notes", "", ""); code != 401 {
		t.Errorf("no token: %d", code)
	}
	if len(fdb.calls) != 0 {
		t.Fatalf("Postgres called: %v", fdb.calls)
	}
	az.ARM[pgServersPath+"/dev-psql/administrators"] = `{"value":[{"properties":{"principalName":"state-admins","objectId":"00000000-0000-0000-0000-0000000000aa"}}]}`
	if code, body := e.call(t, "POST", "/v1/databases/notes", tok, ""); code != 409 || !strings.Contains(body, "not an Entra admin of Postgres server dev-psql") {
		t.Fatalf("not admin: %d %s", code, body)
	}
	az.ARM[pgServersPath] = `{"value":[]}`
	if code, body := e.call(t, "POST", "/v1/databases/notes", tok, ""); code != 409 || !strings.Contains(body, "no Postgres server in env dev") {
		t.Fatalf("no server: %d %s", code, body)
	}
	if len(fdb.calls) != 0 {
		t.Fatalf("Postgres called: %v", fdb.calls)
	}
}

func TestDatabaseAdminSetting(t *testing.T) {
	t.Parallel()
	e, _, fdb := newDBAPI(t, func(s *Server) { s.Postgres.Admin = "dev-admin-override" })
	if code, body := e.call(t, "POST", "/v1/databases/notes", e.is.sign("k1", claims(nil)), ""); code != 200 || fdb.user != "dev-admin-override" {
		t.Fatalf("admin setting: %d %s %s", code, body, fdb.user)
	}
}

func TestDatabaseAttach(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	tok := e.is.sign("k1", claims(nil))
	fdb.created["notes"] = true
	code, body := e.call(t, "POST", "/v1/databases/notes/attach", tok, `{"app":"notes"}`)
	if code != 200 || !strings.Contains(body, `"role":"writer"`) || !strings.Contains(body, `"user":"notes"`) {
		t.Fatalf("attach: %d %s", code, body)
	}
	if len(fdb.calls) != 1 || fdb.calls[0] != "attach notes notes "+notesOID+" service writer" {
		t.Fatalf("postgres: %v", fdb.calls)
	}
	patch := dbWrite(t, az)
	tmpl := patch["properties"].(map[string]any)["template"].(map[string]any)
	if suffix, _ := tmpl["revisionSuffix"].(string); suffix == "" || !strings.Contains(body, `"revision":"notes--`+suffix+`"`) {
		t.Fatalf("no new revision: %v %s", tmpl["revisionSuffix"], body)
	}
	env := envOf(patch)
	want := map[string]string{"PGHOST": pgHost, "PGPORT": "5432", "PGDATABASE": "notes", "PGUSER": "notes", "PGSSLMODE": "require", "DATABASE_URL": "postgres://notes@" + pgHost + ":5432/notes?sslmode=require", "MODE": "dev"}
	for k, v := range want {
		if env[k]["value"] != v {
			t.Errorf("%s = %v, want %s", k, env[k]["value"], v)
		}
	}
	if _, ok := env["PGOPTIONS"]; ok {
		t.Error("PGOPTIONS set for a writer")
	}
	if env["API_KEY"]["secretRef"] != "api-key" || len(env) != 8 {
		t.Fatalf("env: %v", env)
	}
	for _, k := range []string{"PGPASSWORD", "PASSWORD"} {
		if _, ok := env[k]; ok {
			t.Fatalf("%s set", k)
		}
	}
	if strings.Contains(env["DATABASE_URL"]["value"].(string), ":@") || strings.Count(env["DATABASE_URL"]["value"].(string), ":") != 2 {
		t.Fatalf("DATABASE_URL carries a password: %v", env["DATABASE_URL"]["value"])
	}
	tags := patch["tags"].(map[string]any)
	if tags["Database"] != "notes" || tags["DatabaseRole"] != "writer" || tags["DatabaseHost"] != pgHost || tags["ManagedBy"] != "shipelle" || tags["Access"] != "private" {
		t.Fatalf("tags: %v", tags)
	}
	if !strings.Contains(e.logs.String(), `"msg":"db.attach"`) || !strings.Contains(e.logs.String(), `"principalId":"`+notesOID+`"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
}

func TestDatabaseAttachSchemaAdmin(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	if code, body := e.call(t, "POST", "/v1/databases/notes/attach", e.is.sign("k1", claims(nil)), `{"app":"notes","role":"schema_admin"}`); code != 200 {
		t.Fatalf("attach: %d %s", code, body)
	}
	env := envOf(dbWrite(t, az))
	if env["PGOPTIONS"]["value"] != "-c role=notes_schema_admin" || env["DATABASE_URL"]["value"] != "postgres://notes@"+pgHost+":5432/notes?options=-c%20role%3Dnotes_schema_admin&sslmode=require" {
		t.Fatalf("schema_admin env: %v %v", env["PGOPTIONS"], env["DATABASE_URL"])
	}
	if got := pgxOptions(t, env["DATABASE_URL"]["value"].(string)); got != env["PGOPTIONS"]["value"] {
		t.Fatalf("pgx reads DATABASE_URL options %q, PGOPTIONS is %v", got, env["PGOPTIONS"]["value"])
	}
}

func pgxOptions(t *testing.T, dsn string) string {
	t.Helper()
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("pgconn.ParseConfig(%q): %v", dsn, err)
	}
	return cfg.RuntimeParams["options"]
}

func TestDatabaseURLParsesWithPgx(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ role, options string }{
		{pgadmin.SchemaAdmin, "-c role=appdb_schema_admin"},
		{pgadmin.Writer, ""},
		{pgadmin.Reader, ""},
	} {
		dsn := databaseURL(pgHost, "appdb", "app", tc.role)
		if strings.Contains(dsn, "+") {
			t.Errorf("%s: DATABASE_URL %q carries '+', which libpq and pgx keep literally", tc.role, dsn)
		}
		cfg, err := pgconn.ParseConfig(dsn)
		if err != nil {
			t.Fatalf("%s: pgconn.ParseConfig(%q): %v", tc.role, dsn, err)
		}
		if cfg.RuntimeParams["options"] != tc.options {
			t.Errorf("%s: pgx options %q, want %q (%s)", tc.role, cfg.RuntimeParams["options"], tc.options, dsn)
		}
		if cfg.Host != pgHost || cfg.Port != 5432 || cfg.Database != "appdb" || cfg.User != "app" || cfg.Password != "" || cfg.TLSConfig == nil {
			t.Errorf("%s: pgx config host %q port %d db %q user %q password set %v tls %v", tc.role, cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password != "", cfg.TLSConfig != nil)
		}
	}
}

func TestDatabaseReattachRollsCorrectURL(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"ManagedBy":"shipelle","Access":"private","Database":"notes","DatabaseRole":"schema_admin","DatabaseHost":"` + pgHost + `"},"identity":{"principalId":"` + notesOID + `"},"properties":{"template":{"containers":[{"name":"notes","env":[{"name":"PGOPTIONS","value":"-c role=notes_schema_admin"},{"name":"DATABASE_URL","value":"postgres://notes@` + pgHost + `:5432/notes?options=-c+role%3Dnotes_schema_admin&sslmode=require"}]}]}}}`
	code, body := e.call(t, "POST", "/v1/databases/notes/attach", e.is.sign("k1", claims(nil)), `{"app":"notes","role":"schema_admin"}`)
	if code != 200 {
		t.Fatalf("re-attach: %d %s", code, body)
	}
	patch := dbWrite(t, az)
	if suffix, _ := patch["properties"].(map[string]any)["template"].(map[string]any)["revisionSuffix"].(string); suffix == "" {
		t.Fatal("re-attach rolled no new revision")
	}
	env := envOf(patch)
	if got := pgxOptions(t, env["DATABASE_URL"]["value"].(string)); got != "-c role=notes_schema_admin" {
		t.Fatalf("re-attach DATABASE_URL %v: pgx options %q", env["DATABASE_URL"]["value"], got)
	}
}

func TestDatabaseAttachRefuses(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	tok := e.is.sign("k1", claims(nil))
	for name, c := range map[string]struct {
		path, body string
		code       int
		msg        string
	}{
		"no database":  {"/v1/databases/other/attach", `{"app":"notes"}`, 404, "shipelle db create other first"},
		"bad role":     {"/v1/databases/notes/attach", `{"app":"notes","role":"owner"}`, 400, "role must be"},
		"bad app":      {"/v1/databases/notes/attach", `{"app":"Notes"}`, 400, "app name"},
		"no body":      {"/v1/databases/notes/attach", `x`, 400, "body must be"},
		"missing app":  {"/v1/databases/notes/attach", `{"app":"ghost"}`, 404, "shipelle deploy it first"},
		"the server":   {"/v1/databases/notes/attach", `{"app":"shipelle"}`, 409, "protected"},
		"bad database": {"/v1/databases/Notes/attach", `{"app":"notes"}`, 400, "database name"},
	} {
		if code, body := e.call(t, "POST", c.path, tok, c.body); code != c.code || !strings.Contains(body, c.msg) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	az.ARM[appsPath+"terra"] = `{"name":"terra","tags":{"ManagedBy":"terraform"},"identity":{"principalId":"x"},"properties":{"template":{"containers":[{"name":"terra"}]}}}`
	if code, body := e.call(t, "POST", "/v1/databases/notes/attach", tok, `{"app":"terra"}`); code != 409 || !strings.Contains(body, "protected") {
		t.Errorf("terraform app: %d %s", code, body)
	}
	az.ARM[appsPath+"fresh"] = `{"name":"fresh","tags":{"ManagedBy":"shipelle"},"identity":{"type":"UserAssigned"},"properties":{"template":{"containers":[{"name":"fresh"}]}}}`
	if code, body := e.call(t, "POST", "/v1/databases/notes/attach", tok, `{"app":"fresh"}`); code != 409 || !strings.Contains(body, "no managed identity of its own") {
		t.Errorf("no identity: %d %s", code, body)
	}
	az.ARM[appsPath+"other"] = `{"name":"other","tags":{"ManagedBy":"shipelle","Database":"orders","DatabaseRole":"writer","DatabaseHost":"h"},"identity":{"principalId":"y"},"properties":{"template":{"containers":[{"name":"other"}]}}}`
	if code, body := e.call(t, "POST", "/v1/databases/notes/attach", tok, `{"app":"other"}`); code != 409 || !strings.Contains(body, "shipelle db detach orders -a other first") {
		t.Errorf("second database: %d %s", code, body)
	}
	az.ARM[appsPath+"sec"] = `{"name":"sec","tags":{"ManagedBy":"shipelle"},"identity":{"principalId":"z"},"properties":{"template":{"containers":[{"name":"sec","env":[{"name":"DATABASE_URL","secretRef":"database-url"}]}]}}}`
	if code, body := e.call(t, "POST", "/v1/databases/notes/attach", tok, `{"app":"sec"}`); code != 409 || !strings.Contains(body, "shipelle secrets unset") {
		t.Errorf("secret DATABASE_URL: %d %s", code, body)
	}
	if code, _ := e.call(t, "POST", "/v1/databases/notes/attach", e.is.sign("k1", claims(outsider)), `{"app":"notes"}`); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("ARM written by a refused attach: %+v", az.Writes())
	}
	for _, c := range fdb.calls {
		if !strings.HasPrefix(c, "attach other ") {
			t.Fatalf("postgres granted for a refused attach: %v", fdb.calls)
		}
	}
}

func TestDatabaseDetach(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"], fdb.attached["notes"] = true, "notes"
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"ManagedBy":"shipelle","Access":"private","Database":"notes","DatabaseRole":"writer","DatabaseHost":"` + pgHost + `"},"identity":{"principalId":"` + notesOID + `"},"properties":{"template":{"containers":[{"name":"notes","env":[{"name":"MODE","value":"dev"},{"name":"PGHOST","value":"h"},{"name":"PGPORT","value":"5432"},{"name":"PGDATABASE","value":"notes"},{"name":"PGUSER","value":"notes"},{"name":"PGSSLMODE","value":"require"},{"name":"DATABASE_URL","value":"postgres://notes@h:5432/notes?sslmode=require"},{"name":"API_KEY","secretRef":"api-key"}]}]}}}`
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/databases/orders/detach", tok, `{"app":"notes"}`); code != 409 || !strings.Contains(body, "attached to database notes, not orders") {
		t.Fatalf("other database: %d %s", code, body)
	}
	code, body := e.call(t, "POST", "/v1/databases/notes/detach", tok, `{"app":"notes"}`)
	if code != 200 || !strings.Contains(body, `"revoked":true`) {
		t.Fatalf("detach: %d %s", code, body)
	}
	if len(fdb.calls) != 1 || fdb.calls[0] != "detach notes notes" {
		t.Fatalf("postgres: %v", fdb.calls)
	}
	patch := dbWrite(t, az)
	env := envOf(patch)
	if len(env) != 2 || env["MODE"]["value"] != "dev" || env["API_KEY"]["secretRef"] != "api-key" {
		t.Fatalf("env after detach: %v", env)
	}
	tags := patch["tags"].(map[string]any)
	if _, ok := tags["Database"]; ok || tags["ManagedBy"] != "shipelle" || tags["Access"] != "private" {
		t.Fatalf("tags after detach: %v", tags)
	}
	if s, _ := patch["properties"].(map[string]any)["template"].(map[string]any)["revisionSuffix"].(string); s == "" {
		t.Fatal("no new revision")
	}
	if !strings.Contains(e.logs.String(), `"msg":"db.detach"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
}

func TestDeployKeepsDatabaseAttachment(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	az.ARM[appsPath+"hello"] = `{"name":"hello","tags":{"ManagedBy":"shipelle","Access":"public","Database":"hello","DatabaseRole":"schema_admin","DatabaseHost":"` + pgHost + `"},"identity":{"type":"SystemAssigned,UserAssigned","principalId":"p","userAssignedIdentities":{"` + pullIdentity + `":{}}},"properties":{"latestReadyRevisionName":"hello--r1"}}`
	toml := strings.Replace(helloTOML, `ingress = "external"`, `access = "public"`, 1)
	toml = strings.Replace(toml, `MODE = "dev"`, `MODE = "dev"
PGHOST = "from-the-file"`, 1)
	if code, body := e.call(t, "POST", "/v1/apps/hello/deploy", e.is.sign("k1", claims(nil)), deployBody(toml, "v2")); code != 200 {
		t.Fatalf("deploy: %d %s", code, body)
	}
	_, patch := onlyWrite(t, az)
	env := envOf(patch)
	if env["PGHOST"]["value"] != pgHost || env["PGUSER"]["value"] != "hello" || env["PGOPTIONS"]["value"] != "-c role=hello_schema_admin" || env["DATABASE_URL"] == nil || env["GREETING"]["secretRef"] != "greeting" {
		t.Fatalf("env after redeploy: %v", env)
	}
	if got := pgxOptions(t, env["DATABASE_URL"]["value"].(string)); got != "-c role=hello_schema_admin" {
		t.Fatalf("redeploy DATABASE_URL %v: pgx options %q", env["DATABASE_URL"]["value"], got)
	}
	tags := patch["tags"].(map[string]any)
	if tags["Database"] != "hello" || tags["DatabaseRole"] != "schema_admin" || tags["DatabaseHost"] != pgHost {
		t.Fatalf("tags after redeploy: %v", tags)
	}
}

func TestDeployRefusesDatabaseAndRedis(t *testing.T) {
	t.Parallel()
	e, _ := newDeployAPI(t, "shipelle")
	tok := e.is.sign("k1", claims(nil))
	for _, extra := range []string{"database = \"hello\"", "redis = true"} {
		code, raw := e.call(t, "POST", "/v1/apps/hello/deploy", tok, deployBody(strings.Replace(helloTOML, "[scale]", extra+"\n\n[scale]", 1), "v1"))
		var res struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal([]byte(raw), &res)
		body := res.Error
		if code != 400 || !strings.Contains(body, "shipelle db create <db>") || !strings.Contains(body, "shipelle db attach <db> -a hello") || !strings.Contains(body, "shipelle redis attach -a hello") {
			t.Errorf("%s: %d %s", extra, code, body)
		}
	}
}

func TestTokenOID(t *testing.T) {
	t.Parallel()
	if got := tokenOID(tokenWithOID("abc")); got != "abc" {
		t.Fatalf("oid %q", got)
	}
	for _, bad := range []string{"", "a.b", "a.!!.c", "a." + base64.RawURLEncoding.EncodeToString([]byte("[]")) + ".c"} {
		if tokenOID(bad) != "" {
			t.Errorf("%q gave an oid", bad)
		}
	}
}
