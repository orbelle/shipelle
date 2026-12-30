package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

type fakePeople struct {
	mu      sync.Mutex
	missing map[string]bool
	twice   map[string]bool
	status  int
	filters []string
	srv     *httptest.Server
}

var mailFilter = regexp.MustCompile(`^mail eq '([^']*)' or userPrincipalName eq '([^']*)'$`)

func personOID(mail string) string {
	h := fnv.New64a()
	h.Write([]byte(strings.ToLower(mail)))
	return fmt.Sprintf("00000000-0000-4000-8000-%012x", h.Sum64()&0xffffffffffff)
}

func newFakePeople(t *testing.T) *fakePeople {
	p := &fakePeople{missing: map[string]bool{}, twice: map[string]bool{}}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer graph-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if p.status != 0 {
			w.WriteHeader(p.status)
			return
		}
		f := r.URL.Query().Get("$filter")
		p.filters = append(p.filters, f)
		m := mailFilter.FindStringSubmatch(f)
		if r.URL.Path != "/v1.0/users" || m == nil || m[1] != m[2] || r.URL.Query().Get("$select") != "id,mail,userPrincipalName" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mail := m[1]
		users := []map[string]string{}
		if !p.missing[mail] {
			users = append(users, map[string]string{"id": personOID(mail), "mail": strings.ToUpper(mail[:1]) + mail[1:], "userPrincipalName": strings.Replace(mail, "@", "_", 1) + "#EXT#@tenant.onmicrosoft.com"})
		}
		if p.twice[mail] {
			users = append(users, map[string]string{"id": "00000000-0000-4000-8000-000000000002", "mail": mail})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": users})
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakePeople) calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.filters...)
}

func TestDatabaseUsersAdd(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/databases/notes/users", tok, `{"who":"Owner@example.com","role":"schema_admin"}`)
	if code != 200 || !strings.Contains(body, `"who":"owner@example.com"`) || !strings.Contains(body, `"kind":"person"`) || !strings.Contains(body, `"role":"schema_admin"`) {
		t.Fatalf("add person: %d %s", code, body)
	}
	if fdb.calls[0] != "attach notes owner@example.com "+personOID("owner@example.com")+" user schema_admin" {
		t.Fatalf("person grant: %v", fdb.calls)
	}
	if f := fdb.people.calls(); len(f) != 1 || f[0] != "mail eq 'owner@example.com' or userPrincipalName eq 'owner@example.com'" {
		t.Fatalf("graph lookups: %q", f)
	}
	az.ARM[appsPath+"worker"] = `{"name":"worker","tags":{"ManagedBy":"shipelle"},"identity":{"principalId":"w-oid"},"properties":{"template":{"containers":[{"name":"worker"}]}}}`
	if code, body := e.call(t, "POST", "/v1/databases/notes/users", tok, `{"who":"worker","role":"reader"}`); code != 200 || !strings.Contains(body, `"kind":"app"`) {
		t.Fatalf("add app: %d %s", code, body)
	}
	if fdb.calls[1] != "attach notes worker w-oid service reader" {
		t.Fatalf("app grant: %v", fdb.calls)
	}
	if code, _ := e.call(t, "POST", "/v1/databases/notes/users", tok, `{"who":"dev2@example.com"}`); code != 200 || fdb.roles["notes"]["dev2@example.com"] != "writer" {
		t.Fatalf("default role: %d %v", code, fdb.roles)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("ARM written by users add: %+v", az.Writes())
	}
	if !strings.Contains(e.logs.String(), `"msg":"db.users.add"`) || !strings.Contains(e.logs.String(), `"who":"owner@example.com"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
}

func TestDatabaseUsersAddRefuses(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	fdb.roles["notes"] = map[string]string{"dev@example.com": "reader"}
	tok := e.is.sign("k1", claims(nil))
	az.ARM[appsPath+"fresh"] = `{"name":"fresh","tags":{"ManagedBy":"shipelle"},"identity":{"type":"UserAssigned"},"properties":{"template":{"containers":[{"name":"fresh"}]}}}`
	az.ARM[appsPath+"terra"] = `{"name":"terra","tags":{"ManagedBy":"terraform"},"identity":{"principalId":"t"},"properties":{"template":{"containers":[{"name":"terra"}]}}}`
	for name, c := range map[string]struct {
		db, body string
		code     int
		msg      string
	}{
		"other domain":   {"notes", `{"who":"someone@outside.example"}`, 400, "@example.com"},
		"bad upn":        {"notes", `{"who":"a b@example.com"}`, 400, "@example.com"},
		"bad app":        {"notes", `{"who":"Not_An_App"}`, 400, "app name"},
		"unknown app":    {"notes", `{"who":"ghost"}`, 404, "shipelle deploy it first"},
		"no identity":    {"notes", `{"who":"fresh"}`, 409, "no managed identity"},
		"protected":      {"notes", `{"who":"terra"}`, 409, "protected"},
		"the server":     {"notes", `{"who":"shipelle"}`, 409, "protected"},
		"already member": {"notes", `{"who":"dev@example.com","role":"writer"}`, 409, "shipelle db users set-role notes dev@example.com"},
		"bad role":       {"notes", `{"who":"dev3@example.com","role":"superuser"}`, 400, "role must be"},
		"no database":    {"orders", `{"who":"dev3@example.com"}`, 404, "shipelle db create orders first"},
		"bad database":   {"Orders", `{"who":"dev3@example.com"}`, 400, "database name"},
		"no body":        {"notes", `{}`, 400, "body must be"},
	} {
		if code, body := e.call(t, "POST", "/v1/databases/"+c.db+"/users", tok, c.body); code != c.code || !strings.Contains(body, c.msg) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/databases/notes/users", e.is.sign("k1", claims(outsider)), `{"who":"dev3@example.com"}`); code != 403 {
		t.Errorf("outsider: %d", code)
	}
	if len(fdb.calls) != 0 {
		t.Fatalf("granted on a refusal: %v", fdb.calls)
	}
}

func TestDatabaseUsersAddPersonLookup(t *testing.T) {
	t.Parallel()
	e, _, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	fdb.people.missing["nobody@example.com"] = true
	fdb.people.twice["dup@example.com"] = true
	tok := e.is.sign("k1", claims(nil))
	for name, c := range map[string]struct {
		who    string
		status int
		code   int
		msg    string
	}{
		"unknown":    {"nobody@example.com", 0, 404, "nobody signs in as nobody@example.com"},
		"two":        {"dup@example.com", 0, 502, "2 people sign in as dup@example.com"},
		"forbidden":  {"dev@example.com", http.StatusForbidden, 409, "User.ReadBasic.All"},
		"signed out": {"dev@example.com", http.StatusUnauthorized, 409, "User.ReadBasic.All"},
		"graph down": {"dev@example.com", http.StatusInternalServerError, 502, "db.users.add failed"},
	} {
		fdb.people.mu.Lock()
		fdb.people.status = c.status
		fdb.people.mu.Unlock()
		if code, body := e.call(t, "POST", "/v1/databases/notes/users", tok, `{"who":"`+c.who+`"}`); code != c.code || !strings.Contains(body, c.msg) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if len(fdb.calls) != 0 {
		t.Fatalf("granted without a person: %v", fdb.calls)
	}
}

func TestDatabaseUsersSetRole(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	fdb.roles["notes"] = map[string]string{"dev@example.com": "reader"}
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "PUT", "/v1/databases/notes/users/dev@example.com", tok, `{"role":"writer"}`)
	if code != 200 || !strings.Contains(body, `"previous":"reader"`) || fdb.roles["notes"]["dev@example.com"] != "writer" {
		t.Fatalf("set-role: %d %s", code, body)
	}
	if code, body := e.call(t, "PUT", "/v1/databases/notes/users/new@example.com", tok, `{"role":"writer"}`); code != 404 || !strings.Contains(body, "shipelle db users add notes new@example.com") {
		t.Fatalf("not a member: %d %s", code, body)
	}
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"ManagedBy":"shipelle","Database":"notes","DatabaseRole":"writer","DatabaseHost":"h"},"identity":{"principalId":"p"},"properties":{"template":{"containers":[{"name":"notes"}]}}}`
	fdb.roles["notes"]["notes"] = "writer"
	if code, body := e.call(t, "PUT", "/v1/databases/notes/users/notes", tok, `{"role":"reader"}`); code != 409 || !strings.Contains(body, "shipelle db attach notes -a notes --role") {
		t.Fatalf("attached app: %d %s", code, body)
	}
	if code, _ := e.call(t, "PUT", "/v1/databases/notes/users/dev@example.com", tok, `{"role":"root"}`); code != 400 {
		t.Fatalf("bad role: %d", code)
	}
	if f := fdb.people.calls(); len(f) != 0 {
		t.Fatalf("set-role looked people up: %q", f)
	}
}

func TestDatabaseUsersRemove(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	fdb.roles["notes"] = map[string]string{"dev@example.com": "reader", "notes": "writer", "gone-app": "reader"}
	az.ARM[appsPath+"notes"] = `{"name":"notes","tags":{"ManagedBy":"shipelle","Database":"notes","DatabaseRole":"writer","DatabaseHost":"h"},"identity":{"principalId":"p"},"properties":{"template":{"containers":[{"name":"notes"}]}}}`
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "DELETE", "/v1/databases/notes/users/dev@example.com", tok, ""); code != 200 || !strings.Contains(body, `"previous":"reader"`) {
		t.Fatalf("remove: %d %s", code, body)
	}
	if _, still := fdb.roles["notes"]["dev@example.com"]; still {
		t.Fatal("still a member")
	}
	if code, body := e.call(t, "DELETE", "/v1/databases/notes/users/notes", tok, ""); code != 409 || !strings.Contains(body, "shipelle db detach notes -a notes") {
		t.Fatalf("attached app: %d %s", code, body)
	}
	if code, _ := e.call(t, "DELETE", "/v1/databases/notes/users/gone-app", tok, ""); code != 200 {
		t.Fatalf("an app destroyed since: %d", code)
	}
	if code, body := e.call(t, "DELETE", "/v1/databases/notes/users/dev@example.com", tok, ""); code != 404 || !strings.Contains(body, "has no role") {
		t.Fatalf("again: %d %s", code, body)
	}
	if len(az.Writes()) != 0 {
		t.Fatalf("ARM written: %+v", az.Writes())
	}
	if !strings.Contains(e.logs.String(), `"msg":"db.users.remove"`) {
		t.Fatalf("no audit:\n%s", e.logs.String())
	}
	if f := fdb.people.calls(); len(f) != 0 {
		t.Fatalf("remove looked people up: %q", f)
	}
}

func TestDatabaseUsersList(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	fdb.created["notes"] = true
	fdb.roles["notes"] = map[string]string{"owner@example.com": "schema_admin", "notes": "writer"}
	az.ARM[appsPath[:len(appsPath)-1]] = `{"value":[{"name":"notes","tags":{"Database":"notes"}},{"name":"other","tags":{"Database":"orders"}}]}`
	code, body := e.call(t, "GET", "/v1/databases/notes/users", e.is.sign("k1", claims(nil)), "")
	var res struct {
		Users []dbUser `json:"users"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &res) != nil || len(res.Users) != 2 {
		t.Fatalf("list: %d %s", code, body)
	}
	if res.Users[1] != (dbUser{Name: "owner@example.com", Role: "schema_admin", Kind: "person"}) || res.Users[0] != (dbUser{Name: "notes", Role: "writer", Kind: "app", Attached: true}) {
		t.Fatalf("users: %+v", res.Users)
	}
	if code, body := e.call(t, "GET", "/v1/databases/orders/users", e.is.sign("k1", claims(nil)), ""); code != 404 {
		t.Fatalf("missing database: %d %s", code, body)
	}
}

func TestDatabaseUsersAddLogsGraphRefusal(t *testing.T) {
	t.Parallel()
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":{"code":"Authorization_RequestDenied","message":"Insufficient privileges to complete the operation."}}`)
	}))
	t.Cleanup(denied.Close)
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"https://graph.microsoft.com","appid":"app-1","oid":"oid-1","roles":["Application.ReadWrite.OwnedBy"],"iat":1796320000,"exp":1796406400}`))
	graphTok := "hdr." + payload + ".sig-secret"
	e, _, fdb := newDBAPI(t, func(s *Server) {
		s.Entra.Graph = Graph{URL: denied.URL, Tokens: staticTokens(graphTok), HTTP: denied.Client()}
	})
	fdb.created["notes"] = true
	tok := e.is.sign("k1", claims(nil))
	if code, body := e.call(t, "POST", "/v1/databases/notes/users", tok, `{"who":"dev@example.com"}`); code != 409 || !strings.Contains(body, "User.ReadBasic.All") {
		t.Fatalf("refusal: %d %s", code, body)
	}
	logs := e.logs.String()
	for _, want := range []string{
		`"msg":"db.users.add refused"`, `"graph_status":403`, `"graph_code":"Authorization_RequestDenied"`,
		`"graph_message":"Insufficient privileges to complete the operation."`, `"token_aud":"https://graph.microsoft.com"`,
		`"token_appid":"app-1"`, `"token_oid":"oid-1"`, `"token_roles":["Application.ReadWrite.OwnedBy"]`,
		`"token_issued":"2026-12-03T17:46:40Z"`, `"token_expires":"2026-12-04T17:46:40Z"`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("log lacks %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "sig-secret") || strings.Contains(logs, payload) {
		t.Fatalf("the Graph token was logged:\n%s", logs)
	}
	if len(fdb.calls) != 0 {
		t.Fatalf("granted without a person: %v", fdb.calls)
	}
}
