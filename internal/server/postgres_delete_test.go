package server

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/pgadmin"
)

const confirmOrders = `{"confirm":"orders"}`

func newDeleteAPI(t *testing.T, apps, jobs string) (*apiEnv, *azfake.Server, *fakeDB, string) {
	t.Helper()
	e, az, fdb := newDBAPI(t, func(s *Server) {
		s.People = people(t, "read@example.com=reader, dev@example.com=deployer, boss@example.com=admin, bob@example.com=deployer:hello, agent:deploy-bot=deployer")
		s.Postgres.Caches = Config{CacheDatabase: DefaultCacheDatabase, CacheDSN: "postgres://cache@127.0.0.1/other_cache"}.CacheDatabases()
	})
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + apps + `]}`
	withJobs(az, jobs)
	fdb.created["orders"] = true
	return e, az, fdb, e.is.person("boss@example.com")
}

func undeleted(t *testing.T, az *azfake.Server, fdb *fakeDB) {
	t.Helper()
	if len(fdb.calls) != 0 || !fdb.created["orders"] || len(az.Writes()) != 0 {
		t.Errorf("something changed: %v %+v", fdb.calls, az.Writes())
	}
}

func TestAnAdminDeletesADatabaseThatNothingUses(t *testing.T) {
	t.Parallel()
	elsewhere := `{"name":"web","tags":{"Database":"orders","DatabaseHost":"old-psql.postgres.database.azure.com"}},{"name":"api","tags":{"Database":"users","DatabaseHost":"` + pgHost + `"}}`
	e, az, fdb, boss := newDeleteAPI(t, elsewhere, nightlyJSON)
	fdb.roles["orders"] = map[string]string{"dev@example.com": "writer", "gone-app": "reader"}
	fdb.open = []pgadmin.Connection{{Name: "dev@example.com", Count: 2}}
	const uses = `"users":[{"name":"dev@example.com","role":"writer","kind":"person","attached":false},{"name":"gone-app","role":"reader","kind":"app","attached":false}],"connections":[{"name":"dev@example.com","count":2}]`
	code, body := e.call(t, "GET", "/v1/databases/orders/deletion", boss, "")
	if code != 200 || !strings.Contains(body, uses) || !strings.Contains(body, `"deleted":false`) {
		t.Fatalf("who uses it: %d %s", code, body)
	}
	for _, unconfirmed := range []string{"", `{"confirm":"users"}`} {
		if code, body := e.call(t, "DELETE", "/v1/databases/orders", boss, unconfirmed); code != 400 {
			t.Errorf("with %q: %d %s", unconfirmed, code, body)
		}
	}
	undeleted(t, az, fdb)
	code, body = e.call(t, "DELETE", "/v1/databases/orders", boss, confirmOrders)
	if code != 200 || !strings.Contains(body, `"deleted":true`) || !strings.Contains(body, uses) || fdb.created["orders"] {
		t.Fatalf("delete: %d %s", code, body)
	}
	if log := e.logs.String(); !strings.Contains(log, `"msg":"db.delete","caller":"boss@example.com"`) || !strings.Contains(log, `"database":"orders"`) {
		t.Errorf("not logged: %s", log)
	}
	for method, path := range map[string]string{"DELETE": "/v1/databases/orders", "GET": "/v1/databases/orders/deletion"} {
		if code, body := e.call(t, method, path, boss, confirmOrders); code != 404 || !strings.Contains(body, "no database orders in env dev") {
			t.Errorf("%s of a missing one: %d %s", method, code, body)
		}
	}
}

func TestWithoutAListEveryoneDeletesADatabase(t *testing.T) {
	t.Parallel()
	e, _, fdb, _ := newDeleteAPI(t, "", "")
	e.s.People = nil
	if code, body := e.as(t, "DELETE", "/v1/databases/orders", confirmOrders); code != 200 || fdb.created["orders"] {
		t.Fatalf("%d %s", code, body)
	}
}

func TestADatabaseInUseIsNotDeleted(t *testing.T) {
	t.Parallel()
	const web = `{"name":"web","tags":{}}`
	for name, c := range map[string]struct {
		apps, jobs string
		roles      map[string]string
		want       []string
	}{
		"attached":        {attachedJSON + "," + web, nightlyJSON, map[string]string{"hello": "writer", nightlyUser: "writer", "web": "reader"}, []string{"app hello is attached", "app web has a role", "schedule nightly of app hello"}},
		"only the tag":    {attachedJSON, "", nil, []string{"app hello is attached to it (shipelle db detach orders -a hello)"}},
		"only a role":     {web, "", map[string]string{"web": "reader"}, []string{"app web has a role on it (shipelle db users remove orders web)"}},
		"only a schedule": {`{"name":"hello","tags":{}}`, nightlyJSON, map[string]string{nightlyUser: "writer"}, []string{"schedule nightly of app hello has a role"}},
	} {
		e, az, fdb, boss := newDeleteAPI(t, c.apps, c.jobs)
		if c.roles != nil {
			fdb.roles["orders"] = c.roles
		}
		for method, path := range map[string]string{"DELETE": "/v1/databases/orders", "GET": "/v1/databases/orders/deletion"} {
			code, body := e.call(t, method, path, boss, confirmOrders)
			for _, want := range c.want {
				if code != 409 || !strings.Contains(body, want) {
					t.Errorf("%s, %s, want %q: %d %s", name, method, want, code, body)
				}
			}
		}
		undeleted(t, az, fdb)
	}
}

func TestADatabaseIsKeptWhenItsUseIsNotKnown(t *testing.T) {
	t.Parallel()
	for _, path := range []string{strings.TrimSuffix(appsPath, "/"), jobsList} {
		e, az, fdb, boss := newDeleteAPI(t, "", "")
		az.Fail["GET "+path] = 403
		if code, body := e.call(t, "DELETE", "/v1/databases/orders", boss, confirmOrders); code < 400 {
			t.Errorf("%s: %d %s", path, code, body)
		}
		undeleted(t, az, fdb)
	}
}

func TestADatabaseThatShipelleDidNotCreateIsNotDeleted(t *testing.T) {
	t.Parallel()
	e, az, fdb, boss := newDeleteAPI(t, "", "")
	fdb.foreign = "theirs"
	for db, want := range map[string]struct {
		code int
		why  string
	}{
		"theirs":             {409, "shipelle did not create the database"},
		DefaultCacheDatabase: {409, "is the cache of the dashboard"},
		"other_cache":        {409, "is the cache of the dashboard"},
		"postgres":           {400, "not postgres"},
		"template1":          {400, "not postgres"},
		"azure_maintenance":  {400, "not postgres"},
	} {
		fdb.created[db] = true
		for method, path := range map[string]string{"DELETE": "/v1/databases/" + db, "GET": "/v1/databases/" + db + "/deletion"} {
			if code, body := e.call(t, method, path, boss, `{"confirm":"`+db+`"}`); code != want.code || !strings.Contains(body, want.why) {
				t.Errorf("%s %s: %d %s", method, db, code, body)
			}
		}
	}
	undeleted(t, az, fdb)
}

func TestOnlyAnAdminDeletesADatabase(t *testing.T) {
	t.Parallel()
	e, az, fdb, _ := newDeleteAPI(t, "", "")
	e.giveAgents("deploy-bot")
	callers := map[string]string{"read@example.com": e.is.person("read@example.com"), "dev@example.com": e.is.person("dev@example.com"), "bob@example.com": e.is.person("bob@example.com"), "agent:deploy-bot": agentCredential("deploy-bot")}
	for who, cred := range callers {
		for method, path := range map[string]string{"DELETE": "/v1/databases/orders", "GET": "/v1/databases/orders/deletion"} {
			e.logs.Reset()
			code, body := e.call(t, method, path, cred, confirmOrders)
			if code != 403 || !strings.Contains(e.logs.String(), `"msg":"denied","caller":"`+who+`"`) {
				t.Errorf("%s by %s: %d %s, log %s", method, who, code, body, e.logs.String())
			}
		}
	}
	undeleted(t, az, fdb)
	tokens := newTokenAPI(t)
	for _, scope := range []string{ScopeDeploy, ScopeSecrets} {
		tok := tokens.create(t, "hello", `{"scope":"`+scope+`"}`)["token"]
		tokens.logs.Reset()
		if code, body := tokens.call(t, "DELETE", "/v1/databases/orders", tok, confirmOrders); code != 403 || !strings.Contains(tokens.logs.String(), `"msg":"denied"`) {
			t.Errorf("a %s token: %d %s", scope, code, body)
		}
	}
}

func TestADeletionThatFailsOrLeavesRolesSaysSo(t *testing.T) {
	t.Parallel()
	e, _, fdb, boss := newDeleteAPI(t, "", "")
	fdb.err = errors.New("DROP DATABASE: permission denied")
	if code, body := e.call(t, "DELETE", "/v1/databases/orders", boss, confirmOrders); code != 502 || !strings.Contains(body, "permission denied") || !fdb.created["orders"] {
		t.Errorf("failed: %d %s", code, body)
	}
	fdb.err, fdb.left = nil, "orders_reader (owns a table)"
	if code, body := e.call(t, "DELETE", "/v1/databases/orders", boss, confirmOrders); code != 200 || !strings.Contains(body, `"rolesLeft":"orders_reader (owns a table)"`) {
		t.Errorf("roles left: %d %s", code, body)
	}
}

func TestCacheDatabasesAreTheOnesOfTheSettings(t *testing.T) {
	t.Parallel()
	if got := (Config{CacheDatabase: "cache_a"}).CacheDatabases(); !slices.Equal(got, []string{"cache_a"}) {
		t.Errorf("without a DSN: %v", got)
	}
}
