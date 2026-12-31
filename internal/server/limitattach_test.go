package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/azfake"
)

const attachList = "ann@example.com=admin, dev@example.com=deployer, bob@example.com=deployer:hello+web, cat@example.com=reader:hello+web, agent:deploy-bot=deployer:hello+web"

func attachedApp(name, db, host string) string {
	return `{"name":"` + name + `","tags":{"ManagedBy":"shipelle","Database":"` + db + `","DatabaseRole":"writer","DatabaseHost":"` + host + `"},"identity":{"type":"SystemAssigned","principalId":"` + helloOID + `"},"properties":{"template":{"containers":[{"name":"` + name + `"}]}}}`
}

func withAttachedApps(t *testing.T, e *apiEnv, az *azfake.Server, fdb *fakeDB) {
	t.Helper()
	e.s.People = people(t, attachList)
	e.giveAgents("deploy-bot")
	withBackups(az, `"`+ago(72*time.Hour)+`"`, ago(24*time.Hour))
	az.ARM[pgServersPath+"/dev-psql/databases"] = `{"value":[{"name":"notes"},{"name":"orders"},{"name":"moved"}]}`
	web, payments, hello := attachedApp("web", "notes", pgHost), attachedApp("payments", "orders", pgHost), attachedApp("hello", "moved", "old-psql.postgres.database.azure.com")
	az.ARM[appsPath+"web"], az.ARM[appsPath+"payments"], az.ARM[appsPath+"hello"] = web, payments, hello
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + web + "," + payments + "," + hello + `]}`
	for _, db := range []string{"notes", "orders", "moved"} {
		fdb.created[db] = true
		fdb.roles[db] = map[string]string{"bob@example.com": "reader"}
	}
	fdb.roles["notes"]["web"], fdb.roles["orders"]["payments"], fdb.roles["orders"]["hello"] = "writer", "writer", "reader"
}

func (e *apiEnv) refusedAlike(t *testing.T, who, cred, method, path, body string, outside, missing string) {
	t.Helper()
	code, got := e.call(t, method, strings.ReplaceAll(path, "{it}", outside), cred, strings.ReplaceAll(body, "{it}", outside))
	code2, got2 := e.call(t, method, strings.ReplaceAll(path, "{it}", missing), cred, strings.ReplaceAll(body, "{it}", missing))
	if code != 403 || code2 != 403 || !strings.Contains(got, who+limitedTo+"this is about ") || strings.ReplaceAll(got, outside, missing) != got2 || strings.Contains(got, "payments") {
		t.Errorf("%s %s by %s, outside: %d %s, missing: %d %s", method, path, who, code, got, code2, got2)
	}
}

func TestALimitedEntryReadsOnlyTheDatabasesOfItsApps(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	withAttachedApps(t, e, az, fdb)
	if code, body := e.call(t, "GET", "/v1/databases", e.is.person("dev@example.com"), ""); code != 200 || !strings.Contains(body, `"orders"`) || !strings.Contains(body, `"notes"`) || !strings.Contains(body, `"moved"`) {
		t.Errorf("without a limit: %d %s", code, body)
	}
	for who, cred := range map[string]string{"bob@example.com": e.is.person("bob@example.com"), "cat@example.com": e.is.person("cat@example.com"), "agent:deploy-bot": agentCredential("deploy-bot")} {
		code, body := e.call(t, "GET", "/v1/databases", cred, "")
		if code != 200 || !strings.Contains(body, `"notes"`) || strings.Contains(body, "orders") || strings.Contains(body, "moved") {
			t.Errorf("%s lists: %d %s", who, code, body)
		}
		for _, what := range []string{"backups", "users"} {
			if code, body := e.call(t, "GET", "/v1/databases/notes/"+what, cred, ""); code != 200 || !strings.Contains(body, `"database":"notes"`) {
				t.Errorf("%s, %s inside: %d %s", who, what, code, body)
			}
			e.refusedAlike(t, who, cred, "GET", "/v1/databases/{it}/"+what, "", "orders", "ghost")
			e.refusedAlike(t, who, cred, "GET", "/v1/databases/{it}/"+what, "", "moved", "ghost")
		}
	}
	if len(az.Writes()) != 0 || len(fdb.calls) != 0 {
		t.Errorf("a read changed something: %+v %v", az.Writes(), fdb.calls)
	}
}

func TestALimitedEntryNeitherAttachesADatabaseNorGivesARole(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	withAttachedApps(t, e, az, fdb)
	for who, cred := range map[string]string{"bob@example.com": e.is.person("bob@example.com"), "agent:deploy-bot": agentCredential("deploy-bot")} {
		for _, db := range []string{"notes", "orders", "ghost"} {
			for _, c := range [][3]string{
				{"POST", "", ""},
				{"POST", "/attach", `{"app":"web"}`},
				{"POST", "/users", `{"who":"web","role":"reader"}`},
				{"PUT", "/users/bob@example.com", `{"role":"writer"}`},
				{"DELETE", "/users/bob@example.com", ""},
			} {
				if code, body := e.call(t, c[0], "/v1/databases/"+db+c[1], cred, c[2]); code != 403 || !strings.Contains(body, who+limitedTo+"this is about the whole environment") {
					t.Errorf("%s %s%s by %s: %d %s", c[0], db, c[1], who, code, body)
				}
			}
		}
	}
	if len(az.Writes()) != 0 || len(fdb.calls) != 0 {
		t.Errorf("a refusal changed something: %+v %v", az.Writes(), fdb.calls)
	}
}

func TestALimitedEntryDetachesADatabaseFromAnAppInside(t *testing.T) {
	t.Parallel()
	e, az, fdb := newDBAPI(t)
	withAttachedApps(t, e, az, fdb)
	bob := e.is.person("bob@example.com")
	for _, app := range []string{"web", "hello"} {
		e.refusedAlike(t, "bob@example.com", bob, "POST", "/v1/databases/{it}/detach", `{"app":"`+app+`"}`, "orders", "ghost")
	}
	e.refusedAlike(t, "bob@example.com", bob, "POST", "/v1/databases/{it}/detach", `{"app":"hello"}`, "moved", "ghost")
	if code, body := e.call(t, "POST", "/v1/databases/orders/detach", bob, `{"app":"payments"}`); code != 403 || !strings.Contains(body, limitedTo+"this is about payments") {
		t.Errorf("an app outside: %d %s", code, body)
	}
	if len(az.Writes()) != 0 || len(fdb.calls) != 0 {
		t.Fatalf("a refusal changed something: %+v %v", az.Writes(), fdb.calls)
	}
	if code, body := e.call(t, "POST", "/v1/databases/notes/detach", bob, `{"app":"web"}`); code != 200 || fdb.roles["notes"]["web"] != "" {
		t.Errorf("inside: %d %s %v", code, body, fdb.roles)
	}
}

func TestALimitedPersonConnectsToADatabaseOfAnAppInside(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, true)
	az := ce.az
	withAttachedApps(t, ce.e, az, ce.fdb)
	dial := func(db string) (*websocket.Conn, *http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return websocket.Dial(ctx, "ws"+strings.TrimPrefix(ce.e.srv.URL, "http")+"/v1/databases/"+db+"/connect", &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": []string{"Bearer " + ce.e.is.person("bob@example.com")}, ClientHeader: []string{"v1.0.0"}},
		})
	}
	var said []string
	for _, db := range []string{"orders", "ghost"} {
		_, resp, err := dial(db)
		if err == nil || resp == nil || resp.StatusCode != 403 {
			t.Fatalf("%s: %v %v", db, resp, err)
		}
		b, _ := io.ReadAll(resp.Body)
		said = append(said, strings.ReplaceAll(string(b), db, "it"))
	}
	if said[0] != said[1] || !strings.Contains(said[0], limitedTo+"this is about the database it") || ce.entra.startCount() != 0 {
		t.Errorf("outside and missing: %q", said)
	}
	c, _, err := dial("notes")
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	readControl(t, c)
	if m := readControl(t, c); m.Type != "ready" || m.User != "bob@example.com" || m.Database != "notes" {
		t.Errorf("inside: %+v", m)
	}
}

func newLimitedServices(t *testing.T, limit string) (*servicesEnv, string) {
	t.Helper()
	e := newServicesAPI(t)
	e.s.People = people(t, "dev@example.com=deployer, bob@example.com=deployer:"+limit)
	return e, e.is.person("bob@example.com")
}

func usingBoth(e *servicesEnv) {
	e.az.ARM[appsPath+"hello"] = strings.Replace(helloAppJSON, `"Access":"public"`, `"Access":"public","DataSets":"users:reader","DataURL":"u","DataAudience":"a","Uses-search-api":"*:reader","Uses-search-api-url":"u","Uses-search-api-audience":"a"`, 1)
}

func TestALimitedEntryAttachesOnlyAServiceInside(t *testing.T) {
	t.Parallel()
	inside, bob := newLimitedServices(t, "hello+search-api+data-api")
	for path, body := range map[string]string{"/v1/services/search-api": `{"app":"hello"}`, "/v1/services/data-api": `{"app":"hello","dataset":"users"}`, "/v1/data/users": `{"app":"hello"}`} {
		if code, got := inside.call(t, "POST", path+"/attach", bob, body); code != 200 || !strings.Contains(got, `"attached":true`) {
			t.Errorf("%s, both inside: %d %s", path, code, got)
		}
	}
	e, bob := newLimitedServices(t, "hello+web")
	usingBoth(e)
	e.refusedAlike(t, "bob@example.com", bob, "POST", "/v1/services/{it}/attach", `{"app":"hello"}`, "search-api", "ghost")
	e.refusedAlike(t, "bob@example.com", bob, "POST", "/v1/data/{it}/attach", `{"app":"hello"}`, "users", "ghosts")
	for _, path := range []string{"/v1/services/hello/attach", "/v1/services/data-api/detach", "/v1/data/users/attach", "/v1/data/users/detach"} {
		e.refusedAlike(t, "bob@example.com", bob, "POST", path, `{"app":"{it}"}`, "loud", "ghost")
	}
	if len(e.az.Writes()) != 0 || len(e.up.seen) != 0 {
		t.Errorf("a refusal wrote or asked a service: %+v %+v", e.az.Writes(), e.up.seen)
	}
}

func TestALimitedEntryDetachesAServiceFromAnAppInside(t *testing.T) {
	t.Parallel()
	for path, body := range map[string]string{"/v1/services/search-api": `{"app":"hello"}`, "/v1/services/data-api": `{"app":"hello","dataset":"users"}`, "/v1/data/users": `{"app":"hello"}`} {
		e, bob := newLimitedServices(t, "hello+web")
		e.refusedAlike(t, "bob@example.com", bob, "POST", path+"/detach", body, "nothing", "nothing")
		usingBoth(e)
		if code, got := e.call(t, "POST", path+"/detach", bob, body); code != 200 || len(e.az.Writes()) != 1 {
			t.Errorf("%s, attached and outside: %d %s", path, code, got)
		}
	}
	e, bob := newLimitedServices(t, "hello+web")
	e.refusedAlike(t, "bob@example.com", bob, "POST", "/v1/services/{it}/detach", `{"app":"hello"}`, "search-api", "ghost")
	usingBoth(e)
	e.refusedAlike(t, "bob@example.com", bob, "POST", "/v1/services/data-api/detach", `{"app":"hello","dataset":"{it}"}`, "search", "ghost")
	e.refusedAlike(t, "bob@example.com", bob, "POST", "/v1/data/{it}/detach", `{"app":"hello"}`, "search", "ghost")
}

func TestALimitedEntryReadsTheRegister(t *testing.T) {
	t.Parallel()
	e, bob := newLimitedServices(t, "hello+web")
	dev := e.is.person("dev@example.com")
	for _, path := range []string{"/v1/services", "/v1/services/search-api", "/v1/services/data-api/users", "/v1/data", "/v1/data/users"} {
		code, body := e.call(t, "GET", path, bob, "")
		if free, want := e.call(t, "GET", path, dev, ""); code != 200 || free != 200 || body != want {
			t.Errorf("%s: %d %s, without a limit %d %s", path, code, body, free, want)
		}
	}
}

func TestALimitedEntryProxiesAsAnAppInside(t *testing.T) {
	t.Parallel()
	inside, bob := newLimitedServices(t, "hello+search-api")
	if code, body := inside.call(t, "GET", "/v1/proxy/search-api/hello/x", bob, ""); code != http.StatusTeapot {
		t.Errorf("a service inside: %d %s", code, body)
	}
	e, bob := newLimitedServices(t, "hello+web")
	e.refusedAlike(t, "bob@example.com", bob, "GET", "/v1/proxy/{it}/hello/x", "", "search-api", "ghost")
	e.refusedAlike(t, "bob@example.com", bob, "GET", "/v1/proxy/{it}/hello/x", "", "data-api", "ghost")
	e.refusedAlike(t, "bob@example.com", bob, "GET", "/v1/proxy/data-api/{it}/x", "", "loud", "ghost")
	if len(e.up.seen) != 0 {
		t.Errorf("a refused call reached a service: %+v", e.up.seen)
	}
	usingBoth(e)
	for _, svc := range []string{"search-api", "data-api"} {
		if code, body := e.call(t, "GET", "/v1/proxy/"+svc+"/hello/x", bob, ""); code != http.StatusTeapot || e.up.last().Header.Get(HeaderPerson) != "bob@example.com" {
			t.Errorf("%s, attached: %d %s", svc, code, body)
		}
	}
}

func TestTheServerFollowsNoRedirectForALimitedCaller(t *testing.T) {
	t.Parallel()
	e, bob := newLimitedServices(t, "hello+search-api+data-api")
	var mu sync.Mutex
	var asked []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/payments" {
			_, _ = w.Write([]byte("# a page of payments\n\n## Data sets\n\n- [users](/docs/users)\n"))
			return
		}
		http.Redirect(w, r, "http://payments.internal/payments", http.StatusFound)
	}))
	t.Cleanup(up.Close)
	e.s.Data.HTTP = &http.Client{Transport: internalHosts{toServer{up.Listener.Addr().String()}}}
	for _, path := range []string{"/v1/services", "/v1/services/search-api", "/v1/services/data-api/users", "/v1/data", "/v1/data/users", "/v1/proxy/search-api/hello/x"} {
		asked = nil
		code, body := e.call(t, "GET", path, bob, "")
		if slices.Contains(asked, "/payments") || len(asked) == 0 || strings.Contains(body, "a page of payments") {
			t.Errorf("%s by a limited caller: %d %s, asked %v", path, code, body, asked)
		}
		asked = nil
		if code, body := e.call(t, "GET", path, e.is.person("dev@example.com"), ""); code != 200 || !slices.Contains(asked, "/payments") {
			t.Errorf("%s without a limit: %d %s, asked %v", path, code, body, asked)
		}
	}
	for path, body := range map[string]string{"/v1/services/search-api/attach": `{"app":"hello"}`, "/v1/data/users/attach": `{"app":"hello"}`} {
		asked = nil
		if code, got := e.call(t, "POST", path, bob, body); code != 502 || slices.Contains(asked, "/payments") {
			t.Errorf("%s: %d %s, asked %v", path, code, got, asked)
		}
	}
}

func TestTheSchedulesOfAnAppMadeAgainGetTheRoleOfItsName(t *testing.T) {
	t.Parallel()
	e, _, db := newScheduleAPI(t, attachedJSON)
	if code, body := e.as(t, "DELETE", "/v1/apps/hello", `{"confirm":"hello"}`); code != 200 || db.roles["orders"]["hello"] != "writer" {
		t.Fatalf("destroy leaves the role: %d %s %v", code, body, db.roles)
	}
	again := func(want int) {
		t.Helper()
		e, az, db2 := newScheduleAPI(t, strings.Replace(attachedJSON, `"Database":"orders","DatabaseRole":"writer","DatabaseHost":"`+pgHost+`"`, `"Made":"again"`, 1))
		db2.roles = db.roles
		az.Then[nightlyPath] = []string{nightlyJSON}
		if code, body := e.as(t, "POST", "/v1/apps/hello/deploy", deployBody(helloTOML+nightlyTOML, "v2")); code != 200 {
			t.Fatalf("deploy: %d %s", code, body)
		}
		got := 0
		for who, role := range db.roles["orders"] {
			if kindOf(who) == "schedule" && role == "writer" {
				got++
			}
		}
		if got != want {
			t.Errorf("schedules with a role: %v, want %d", db.roles, want)
		}
	}
	again(1)
	if code, body := e.as(t, "DELETE", "/v1/databases/orders/users/hello", ""); code != 200 || len(db.roles["orders"]) != 0 {
		t.Fatalf("remove: %d %s %v", code, body, db.roles)
	}
	again(0)
}
