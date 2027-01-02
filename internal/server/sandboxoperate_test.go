package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/dashpb"
)

func newSandboxAPI(t *testing.T, opts ...func(*Server)) (*apiEnv, *fakeSandboxGroup, func(string, string, string) (int, string)) {
	t.Helper()
	e, az, f := newSandboxDeployAPI(t, opts...)
	e.s.waits.sandboxPowerLimit, e.s.waits.sandboxExecLimit = time.Minute, time.Minute
	az.Fail["DELETE "+appsPath+"hello"] = 204
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[]}`
	f.add("diskimages", "image-1", "hello", "hello--d1", "")
	f.add("sandboxes", "box-1", "hello", "hello--d1", "image-1")
	tok := e.is.sign("k1", claims(nil))
	t.Cleanup(func() {
		for _, w := range az.Writes() {
			if w.Method != "DELETE" {
				t.Errorf("a container app was changed: %+v", w)
			}
		}
	})
	return e, f, func(method, path, body string) (int, string) {
		t.Helper()
		return e.call(t, method, path, tok, body)
	}
}

func TestStatusOfASandbox(t *testing.T) {
	t.Parallel()
	_, f, call := newSandboxAPI(t)
	code, raw := call("GET", "/v1/apps/hello", "")
	for _, want := range []string{`"name":"hello"`, `"type":"sandbox"`, `"image":"reg.example/hello@sha256:hello--d1","digest":"sha256:hello--d1"`, `"revision":"hello--d1"`, `"id":"box-1"`, `"group":"workers"`, `"state":"Running"`, `"cpu":"4000m"`, `"memory":"8192Mi"`, `"disk":"81920Mi"`, `"created":"2026-12-27T09:22:02Z"`} {
		if code != 200 || !strings.Contains(raw, want) {
			t.Errorf("%d lacks %s: %s", code, want, raw)
		}
	}
	if code, raw := call("GET", "/v1/apps/ghost", ""); code != 404 {
		t.Errorf("an app that does not exist: %d %s", code, raw)
	}
	f.refuse["GET sandboxes"], f.message = 503, "down"
	if code, raw := call("GET", "/v1/apps/ghost", ""); code == 200 || code == 404 || !strings.Contains(raw, "sandbox group workers could not be read") {
		t.Errorf("a group that cannot be read: %d %s", code, raw)
	}
}

func TestStopAndStartOfASandbox(t *testing.T) {
	t.Parallel()
	e, f, call := newSandboxAPI(t)
	f.power = []string{"Stopping", "Stopped"}
	if code, raw := call("POST", "/v1/apps/hello/stop", ""); code != 200 || !strings.Contains(raw, `"state":"done"`) {
		t.Fatalf("stop: %d %s", code, raw)
	}
	if code, raw := call("GET", "/v1/apps", ""); code != 200 || !strings.Contains(raw, `"id":"box-1"`) || !strings.Contains(raw, `"state":"Stopped"`) {
		t.Errorf("a stopped sandbox is not listed: %d %s", code, raw)
	}
	if code, raw := call("POST", "/v1/apps/hello/exec", `{"command":["id"]}`); code != 409 || !strings.Contains(raw, "shipelle start hello") {
		t.Errorf("exec in a stopped sandbox: %d %s", code, raw)
	}
	if code, raw := call("POST", "/v1/apps/hello/stop", ""); code != 200 {
		t.Errorf("stop of a stopped one: %d %s", code, raw)
	}
	f.power = []string{"Creating", "Running"}
	if code, raw := call("POST", "/v1/apps/hello/start", ""); code != 200 || !strings.Contains(raw, `"state":"done"`) {
		t.Fatalf("start: %d %s", code, raw)
	}
	if code, raw := call("GET", "/v1/apps/hello", ""); code != 200 || !strings.Contains(raw, `"state":"Running"`) {
		t.Errorf("status after start: %d %s", code, raw)
	}
	if got := strings.Join(f.writes(), " "); got != "POST sandboxes/box-1/stop POST sandboxes/box-1/resume" {
		t.Errorf("writes: %s", got)
	}
	for _, a := range []string{"app.stop", "app.start"} {
		if n := strings.Count(e.logs.String(), `"msg":"`+a+`","caller":"`); n != 1 {
			t.Errorf("%d lines of %s: %s", n, a, e.logs)
		}
	}
}

func TestAPowerChangeThatTakesLongerIsAccepted(t *testing.T) {
	t.Parallel()
	e, f, call := newSandboxAPI(t)
	e.s.waits.sandboxPowerLimit = 200 * time.Millisecond
	f.power = []string{"Stopping"}
	if code, raw := call("POST", "/v1/apps/hello/stop", ""); code != 200 || !strings.Contains(raw, `"state":"accepted"`) {
		t.Errorf("a slow stop: %d %s", code, raw)
	}
	_, f, call = newSandboxAPI(t)
	f.power = []string{"StopFailed"}
	if code, raw := call("POST", "/v1/apps/hello/stop", ""); code < 400 || !strings.Contains(raw, "Azure failed to stop sandbox box-1") {
		t.Errorf("a stop that fails: %d %s", code, raw)
	}
	f.items["sandboxes/box-1"]["state"] = "Creating"
	for _, action := range []string{"stop", "start"} {
		if code, raw := call("POST", "/v1/apps/hello/"+action, ""); code != 409 || !strings.Contains(raw, "is being created") {
			t.Errorf("%s during a deploy: %d %s", action, code, raw)
		}
	}
}

func TestExecInASandbox(t *testing.T) {
	t.Parallel()
	e, f, call := newSandboxAPI(t, func(s *Server) { s.People = people(t, peopleList) })
	f.ran = `{"exitCode":3,"stdout":"out-text","stderr":"err-text","executionTimeMs":5}`
	code, raw := call("POST", "/v1/apps/hello/exec", `{"command":["sh","-c","echo secret-arg"]}`)
	var got map[string]any
	_ = json.Unmarshal([]byte(raw), &got)
	if code != 200 || got["exitCode"] != 3.0 || got["stdout"] != "out-text" || got["stderr"] != "err-text" || got["sandbox"] != "box-1" || got["revision"] != "hello--d1" {
		t.Fatalf("%d %s", code, raw)
	}
	if sent, _ := json.Marshal(f.bodies["executeCommand"]); string(sent) != `[{"args":["-c","echo secret-arg"],"command":"sh"}]` {
		t.Errorf("sent %s", sent)
	}
	if limit := 200 * time.Second; normalWaits.sandboxExecLimit != limit || normalWaits.sandboxPowerLimit != 90*time.Second {
		t.Errorf("the documents say 200 and 90 seconds, not %s and %s", normalWaits.sandboxExecLimit, normalWaits.sandboxPowerLimit)
	}
	logs := e.logs.String()
	for _, want := range []string{`"msg":"exec.start","caller":"dev@example.com"`, `"msg":"exec.end","caller":"dev@example.com"`, `"sandbox":"box-1"`, `"ended_by":"command"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log lacks %s: %s", want, logs)
		}
	}
	for _, private := range []string{"secret-arg", "out-text", "err-text"} {
		if strings.Contains(logs, private) {
			t.Errorf("%s is in the log", private)
		}
	}
	for _, body := range []string{"", "{}", `{"command":[]}`, `{"command":[""]}`} {
		if code, raw := call("POST", "/v1/apps/hello/exec", body); code != 400 {
			t.Errorf("body %q: %d %s", body, code, raw)
		}
	}
	if code, raw := e.call(t, "POST", "/v1/apps/hello/exec", e.is.person("read@example.com"), `{"command":["id"]}`); code != 403 {
		t.Errorf("a reader: %d %s", code, raw)
	}
	if code, raw := call("POST", "/v1/apps/ghost/exec", `{"command":["id"]}`); code != 404 {
		t.Errorf("no such app: %d %s", code, raw)
	}
	e.s.waits.sandboxExecLimit, f.slow = 200*time.Millisecond, time.Minute
	if code, raw := call("POST", "/v1/apps/hello/exec", `{"command":["sleep"]}`); code < 500 || !strings.Contains(raw, "did not end within") || !strings.Contains(e.logs.String(), `"ended_by":"limit"`) {
		t.Errorf("a command that does not end: %d %s", code, raw)
	}
}

func TestExecOutlivesTheServersReadTimeout(t *testing.T) {
	t.Parallel()
	e, f, _ := newSandboxAPI(t)
	f.ran, f.slow = `{"exitCode":0,"stdout":"late"}`, slowAzure
	srv, _ := withTimeouts(t, e.srv.Config.Handler)
	req, _ := http.NewRequest("POST", srv.URL+"/v1/apps/hello/exec", strings.NewReader(`{"command":["sleep"]}`))
	req.Header.Set(ClientHeader, "v1.0.0")
	req.Header.Set("Authorization", "Bearer "+e.is.sign("k1", claims(nil)))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != 200 || got["stdout"] != "late" {
		t.Fatalf("%d %v %v", resp.StatusCode, got, err)
	}
}

func TestWhatASandboxDoesNotHaveIsRefusedWithTheReason(t *testing.T) {
	t.Parallel()
	_, f, call := newSandboxAPI(t, withStorage)
	for path, want := range map[string]string{
		"GET /v1/apps/hello/logs":            "shipelle cannot show what its main process printed",
		"GET /v1/apps/hello/exec":            "Azure does not document the messages of that connection",
		"POST /v1/apps/hello/scale":          "it runs as a sandbox",
		"POST /v1/apps/hello/restart":        "it runs as a sandbox",
		"POST /v1/apps/hello/volumes":        "it runs as a sandbox",
		"POST /v1/apps/hello/secrets/deploy": "it runs as a sandbox",
		"POST /v1/apps/hello/secrets/sync":   "it runs as a sandbox",
		"POST /v1/apps/hello/proof":          "no health proof for hello: it runs as a sandbox, and Azure does not say whether the program in one is healthy",
	} {
		method, p, _ := strings.Cut(path, " ")
		body := map[string]string{"scale": `{"min":0,"max":2}`, "volumes": `{"name":"data"}`, "sync": `{"names":[]}`, "proof": forProd}[p[strings.LastIndex(p, "/")+1:]]
		if code, raw := call(method, p, body); code != 409 || !strings.Contains(raw, want) {
			t.Errorf("%s: %d %s", path, code, raw)
		}
	}
	if w := f.writes(); len(w) != 0 {
		t.Errorf("changed: %v", w)
	}
}

func TestDestroyAndDeployRemoveTheSnapshotsOfAStoppedSandbox(t *testing.T) {
	t.Parallel()
	stopped := func(f *fakeSandboxGroup) {
		f.items["sandboxes/box-1"]["state"] = "Stopped"
		f.items["snapshots/snap-box-1"] = map[string]any{"id": "snap-box-1", "sandboxId": "box-1"}
		f.items["snapshots/theirs"] = map[string]any{"id": "theirs", "sandboxId": "their-box"}
	}
	e, f, call := newSandboxAPI(t)
	stopped(f)
	if code, _, raw := deployHello(t, e, deployBody(sandboxTOML, "v1")); code != 200 {
		t.Fatalf("deploy: %d %s", code, raw)
	}
	if got := f.left(); got != "diskimages/diskimages-new1 sandboxes/sandboxes-new2 snapshots/theirs" {
		t.Errorf("left after the deploy: %s", got)
	}
	if code, raw := call("DELETE", "/v1/apps/hello", `{"confirm":"hello"}`); code != 200 {
		t.Fatalf("destroy: %d %s", code, raw)
	}
	if got := f.left(); got != "snapshots/theirs" {
		t.Errorf("left after destroy: %s", got)
	}

	e, f, call = newSandboxAPI(t)
	stopped(f)
	f.refuse["GET snapshots"] = 403
	if code, raw := call("DELETE", "/v1/apps/hello", `{"confirm":"hello"}`); code != 200 || !strings.Contains(e.logs.String(), `"msg":"sandboxes.snapshots"`) {
		t.Errorf("destroy without the right to read snapshots: %d %s", code, raw)
	}
}

func dashboardWithSandbox(t *testing.T) (*dashEnv, *fakeSandboxGroup) {
	t.Helper()
	f := newFakeSandboxGroup(t)
	f.add("sandboxes", "box-1", "hello", "hello--d1", "image-1")
	f.items["sandboxes/foreign"] = map[string]any{"id": "foreign", "state": "Running", "labels": map[string]any{"name": "theirs"}}
	e := newDashboard(t, withSandboxes("westeurope/workers"), fastSandboxes, func(s *Server) { s.Sandboxes.URL = f.srv.URL })
	return e, f
}

func TestADeployerStopsAndStartsASandboxInTheDashboard(t *testing.T) {
	t.Parallel()
	e, f := dashboardWithSandbox(t)
	cookie, csrf := e.session(t)
	jar := []*http.Cookie{cookie}
	has := func(path string, want, not []string) {
		t.Helper()
		r := e.do(t, "GET", path, jar, nil, "")
		for _, s := range want {
			if r.code != 200 || !strings.Contains(r.body, s) {
				t.Errorf("%s: %d lacks %q: %s", path, r.code, s, r.body)
			}
		}
		for _, s := range not {
			if strings.Contains(r.body, s) {
				t.Errorf("%s has %q", path, s)
			}
		}
	}
	has("/", []string{`href="/apps/hello"`}, []string{"/apps/foreign", "/apps/theirs"})
	has("/apps/hello", []string{"Running", `<h1>hello <span class="tag tag-type-sandbox">sandbox</span></h1>`, "workers", "cpu 4000m", `action="/apps/hello/stop"`, "cannot show what the program in a sandbox printed"}, []string{`action="/apps/hello/start"`})

	f.power = []string{"Stopped"}
	if r := e.do(t, "POST", "/apps/hello/stop", jar, url.Values{"csrf": {csrf}, "confirm": {"hello"}}, publicURL); r.code != http.StatusSeeOther {
		t.Fatalf("stop: %d %s", r.code, r.body)
	}
	e.collect(t)
	has("/apps/hello?part=state", []string{"Stopped", `action="/apps/hello/start"`}, []string{`action="/apps/hello/stop"`, "<html"})
	f.power = []string{"Running"}
	if r := e.do(t, "POST", "/apps/hello/start", jar, url.Values{"csrf": {csrf}}, publicURL); r.code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", r.code, r.body)
	}
	e.collect(t)
	has("/apps/hello", []string{"Running"}, []string{`action="/apps/hello/start"`})
	if got := f.writes(); !slices.Equal(got, []string{"POST sandboxes/box-1/stop", "POST sandboxes/box-1/resume"}) {
		t.Errorf("writes: %v", got)
	}
	e.server.People = people(t, "dev@example.com=reader")
	has("/apps/hello", []string{"Running"}, nil)
	for _, action := range []string{"stop", "start"} {
		if r := e.do(t, "POST", "/apps/hello/"+action, jar, url.Values{"csrf": {csrf}, "confirm": {"hello"}}, publicURL); r.code != 403 || !strings.Contains(r.body, "has the level reader") {
			t.Errorf("%s by a reader: %d %s", action, r.code, r.body)
		}
	}
	if got := f.writes(); len(got) != 2 {
		t.Errorf("a reader changed something: %v", got)
	}
	if r := e.do(t, "GET", "/apps/ghost", jar, nil, ""); r.code != 404 {
		t.Errorf("no such app: %d", r.code)
	}
}

func TestASandboxGetsNoDatabaseOrService(t *testing.T) {
	t.Parallel()
	f := newFakeSandboxGroup(t)
	f.add("sandboxes", "box-1", "hello", "hello--d1", "image-1")
	e, az, db := newDBAPI(t, withSandboxes("westeurope/workers"), func(s *Server) {
		s.Sandboxes.URL = f.srv.URL
		s.Data = NewDataService(Config{DataApp: "data-api", ServiceAudiencePrefix: testAudiencePrefix, EntraTenantID: dataTenant, EntraLoginURL: "https://login.example"}, http.DefaultClient)
		s.Data.URL = newFakeDataService(t).srv.URL
		s.ServiceTokens = (&fakeTokens{}).source
	})
	az.ARM[strings.TrimSuffix(appsPath, "/")] = `{"value":[` + serviceJSON + `]}`
	db.created["orders"] = true
	db.roles["orders"] = map[string]string{"hello": "writer"}
	tok := e.is.sign("k1", claims(nil))
	for _, c := range [][3]string{
		{"POST", "/v1/databases/orders/attach", `{"app":"hello"}`},
		{"POST", "/v1/databases/orders/detach", `{"app":"hello"}`},
		{"POST", "/v1/databases/orders/users", `{"who":"hello","role":"reader"}`},
		{"PUT", "/v1/databases/orders/users/hello", `{"role":"reader"}`},
		{"POST", "/v1/data/users/attach", `{"app":"hello"}`},
		{"POST", "/v1/services/data-api/attach", `{"app":"hello","dataset":"users"}`},
	} {
		if code, raw := e.call(t, c[0], c[1], tok, c[2]); code != 409 || !strings.Contains(raw, "it runs as a sandbox") {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, raw)
		}
	}
	if len(db.calls) != 0 || len(az.Writes()) != 0 || len(f.writes()) != 0 {
		t.Errorf("a refused call changed something: %v %v %v", db.calls, az.Writes(), f.writes())
	}
	if code, raw := e.call(t, "DELETE", "/v1/databases/orders/users/hello", tok, ""); code != 200 {
		t.Errorf("removing a role that a container app left: %d %s", code, raw)
	}
}

func TestABucketOfAnAppThatIsNowASandbox(t *testing.T) {
	t.Parallel()
	f := newFakeSandboxGroup(t)
	f.add("sandboxes", "box-1", "web", "web--d1", "image-1")
	e := newStorageAPI(t, withSandboxes("westeurope/workers"), fastSandboxes, func(s *Server) { s.Sandboxes.URL = f.srv.URL })
	tok := e.is.sign("k1", claims(nil))
	if code, raw := e.call(t, "POST", "/v1/storage/web", tok, `{"app":"web"}`); code != 200 {
		t.Fatalf("create for a container app: %d %s", code, raw)
	}
	delete(e.az.ARM, appsPath+"web")
	before := len(e.az.Writes())
	if code, raw := e.call(t, "POST", "/v1/storage/more", tok, `{"app":"web"}`); code != 409 || !strings.Contains(raw, "it runs as a sandbox") {
		t.Errorf("create for a sandbox: %d %s", code, raw)
	}
	if n := len(e.az.Writes()); n != before {
		t.Errorf("a refused create wrote: %+v", e.az.Writes()[before:])
	}
	code, raw := e.call(t, "DELETE", "/v1/storage/web", tok, "")
	if code != 200 || !strings.Contains(raw, `"state":"destroyed"`) || !strings.Contains(raw, `"BUCKET_NAME"`) || strings.Contains(raw, `"revision"`) {
		t.Errorf("destroy: %d %s", code, raw)
	}
	if _, ok := e.fv.value("web--bucket-name"); ok {
		t.Error("the secrets of the bucket are left")
	}
	if !strings.Contains(e.logs.String(), `"msg":"storage.destroy","caller"`) {
		t.Errorf("destroy is not recorded: %s", e.logs)
	}
	if w := f.writes(); len(w) != 0 {
		t.Errorf("the sandbox was changed: %v", w)
	}
}

func TestTheDashboardSaysWhyASandboxHasNoLogs(t *testing.T) {
	t.Parallel()
	f := newFakeSandboxGroup(t)
	f.add("sandboxes", "box-1", "hello", "hello--d1", "image-1")
	s, _, _, _ := dashServer(t)
	withSandboxes("westeurope/workers")(s)
	s.Sandboxes.URL = f.srv.URL
	_, err := DashActions{S: s}.Logs(context.Background(), &dashpb.Caller{Name: "dev@example.com"}, "hello", "1h")
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "shipelle cannot show what its main process printed") {
		t.Errorf("logs: %v", err)
	}
}

func TestAppsListsEachSandboxOfShipelleOnce(t *testing.T) {
	t.Parallel()
	e, f, call := newSandboxAPI(t)
	f.add("diskimages", "image-2", "hello", "hello--d2", "")
	f.add("sandboxes", "box-2", "hello", "hello--d2", "image-2")
	f.items["sandboxes/box-2"]["state"] = "Creating"
	f.items["sandboxes/foreign"] = map[string]any{"id": "foreign", "state": "Running", "labels": map[string]any{"name": "theirs"}}
	list := func() map[string]map[string]any {
		t.Helper()
		code, raw := call("GET", "/v1/apps", "")
		var got struct {
			Sandboxes []map[string]any `json:"sandboxes"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil || code != 200 || len(got.Sandboxes) != 2 {
			t.Fatalf("%d %v %s", code, err, raw)
		}
		out := map[string]map[string]any{}
		for _, b := range got.Sandboxes {
			out[b["id"].(string)] = b
		}
		if theirs := out["foreign"]; theirs == nil || theirs["name"] != nil || theirs["image"] != nil {
			t.Errorf("the sandbox of someone else: %v", theirs)
		}
		return out
	}
	if b := list()["box-1"]; b["name"] != "hello" || b["image"] != "reg.example/hello@sha256:hello--d1" || b["tag"] != nil || b["digest"] != "sha256:hello--d1" || b["revision"] != "hello--d1" || b["state"] != "Running" {
		t.Errorf("while the new one is made: %v", b)
	}
	f.items["sandboxes/box-2"]["state"] = "Running"
	if b := list()["box-2"]; b["name"] != "hello" || b["revision"] != "hello--d2" {
		t.Errorf("while both run: %v", b)
	}
	f.refuse["GET diskimages"] = 503
	if b := list()["box-2"]; b["name"] != "hello" || b["image"] != nil || !strings.Contains(e.logs.String(), `"msg":"sandboxes.images"`) {
		t.Errorf("without the disk images: %v", b)
	}
}

func TestTheAppsPageListsBothTypes(t *testing.T) {
	t.Parallel()
	e, f := dashboardWithSandbox(t)
	f.add("diskimages", "image-1", "hello", "hello--d1", "")
	f.add("sandboxes", "box-0", "hello", "hello--d0", "image-0")
	cookie, _ := e.session(t)
	jar := []*http.Cookie{cookie}
	page := func(path string) (rows, rest string) {
		t.Helper()
		r := e.do(t, "GET", path, jar, nil, "")
		_, rows, ok := strings.Cut(r.body, `<tbody id="rows" data-testid="rows">`)
		if !ok {
			t.Fatalf("%s: %d %s", path, r.code, r.body)
		}
		rows, rest, _ = strings.Cut(rows, "</tbody>")
		if !strings.Contains(r.body, " / 3</span>") {
			t.Errorf("%s does not count three apps: %s", path, r.body)
		}
		return rows, rest
	}
	rows, rest := page("/?f=")
	for _, want := range []string{`<a href="/apps/hello">hello</a>`, `data-testid="tag">type:sandbox</a>`, `<a href="/apps/web">web</a>`, `data-testid="tag">type:container</a>`, "state: Running<br>image: reg.example/hello@sha256:hello--d1</td>"} {
		if !strings.Contains(rows, want) {
			t.Errorf("the list lacks %s: %s", want, rows)
		}
	}
	if strings.Count(rows, `href="/apps/hello"`) != 1 {
		t.Errorf("hello is not there once: %s", rows)
	}
	if !strings.Contains(rest, "Sandboxes that shipelle did not deploy") || !strings.Contains(rest, "foreign") || strings.Contains(rest, "box-1") || strings.Contains(rest, "box-0") {
		t.Errorf("the second table: %s", rest)
	}
	if rows, _ := page("/?f=type:container"); strings.Contains(rows, "/apps/hello") || !strings.Contains(rows, "/apps/web") {
		t.Errorf("type:container: %s", rows)
	}

	s := e.openWatched(t, nil, jar)
	f.mu.Lock()
	delete(f.items, "sandboxes/box-0")
	delete(f.items, "sandboxes/foreign")
	f.items["sandboxes/box-1"]["state"] = "Stopped"
	f.mu.Unlock()
	e.collect(t)
	if ev, _ := s.next(t, 5*time.Second); ev.name != "change" {
		t.Errorf("a stopped sandbox pushed %+v", ev)
	}
	if r := e.do(t, "GET", "/?f=type:sandbox&part=rows", jar, nil, ""); !strings.Contains(r.body, "state: Stopped") || !strings.Contains(r.body, "active:no") {
		t.Errorf("the rows after the stop: %s", r.body)
	}
	if rows, rest := page("/"); strings.Contains(rows, "/apps/hello") || strings.Contains(rest, "did not deploy") {
		t.Errorf("a stopped sandbox is active, or the second table is there without a sandbox: %s %s", rows, rest)
	}
}
