package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

type readCall struct {
	method, path, auth string
	query              url.Values
}

type fakeReadServer struct {
	mu       sync.Mutex
	calls    []readCall
	apps     string
	statuses map[string]string
	logs     func(q url.Values) (int, string)
	dbs      string
	env      string
	fail     int
	failBody string
	srv      *httptest.Server
}

const webStatus = `{"env":"dev","app":{"name":"web","image":"sharedregistry.azurecr.io/web:1.2.0","url":"https://web.dev.example.com","access":"private","identity":"p-web","identities":["box-agent","pull-agent"],"lastDeploy":"2026-11-22T06:00:00Z","revisions":[
	{"name":"web--r2","active":true,"traffic":90,"health":"Healthy","state":"Running","replicas":2,"created":"2026-11-22T06:00:00Z"},
	{"name":"web--r1","active":true,"traffic":10,"health":"Healthy","state":"Running","replicas":1,"created":"2026-11-21T06:00:00Z"}]}}`

func newFakeReadServer(t *testing.T) *fakeReadServer {
	f := &fakeReadServer{
		apps: `{"env":"dev","apps":[
			{"name":"api","image":"sharedregistry.azurecr.io/api:0.3.0","revision":"api--r1","health":"unknown","replicas":0,"url":"","access":"internal","status":"Running"},
			{"name":"web","image":"sharedregistry.azurecr.io/web:1.2.0","revision":"web--r2","health":"Healthy","replicas":2,"url":"https://web.dev.example.com","access":"private","status":"Running"}]}`,
		statuses: map[string]string{"web": webStatus},
		logs:     func(url.Values) (int, string) { return 200, `{"env":"dev","app":"web","lines":[]}` },
		dbs: `{"env":"dev","servers":1,"databases":[
			{"server":"dev-psql","name":"orders","charset":"UTF8","collation":"en_US.utf8"},
			{"server":"dev-psql","name":"web","charset":"UTF8","collation":"en_US.utf8"}]}`,
		env: `{"env":"dev","account":"dev@example.com","subscription":"11111111-2222-3333-4444-555555555555","resourceGroup":"dev-rg","location":"westeurope"}`,
	}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, readCall{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.URL.Query()})
		f.mu.Unlock()
		if f.fail != 0 {
			w.WriteHeader(f.fail)
			_, _ = w.Write([]byte(f.failBody))
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case r.URL.Path == "/v1/env":
			_, _ = w.Write([]byte(f.env))
		case r.URL.Path == "/v1/apps":
			_, _ = w.Write([]byte(f.apps))
		case r.URL.Path == "/v1/databases":
			_, _ = w.Write([]byte(f.dbs))
		case len(parts) == 3 && parts[1] == "apps":
			body, ok := f.statuses[parts[2]]
			if !ok {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"app ` + parts[2] + ` not found in env dev"}`))
				return
			}
			_, _ = w.Write([]byte(body))
		case len(parts) == 4 && parts[1] == "apps" && parts[3] == "logs":
			status, body := f.logs(r.URL.Query())
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeReadServer) deps() deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL}
	return deps{
		http:   f.srv.Client(),
		getenv: func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) {
			return auth.Static("server-token"), nil
		},
		now: func() time.Time { return time.Date(2026, 11, 22, 7, 30, 0, 0, time.UTC) },
	}
}

func (f *fakeReadServer) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.method+" "+c.path)
	}
	return out
}

func (f *fakeReadServer) checkOnlyServerReads(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("no request reached the shipelle server")
	}
	for _, c := range f.calls {
		if c.method != http.MethodGet || !strings.HasPrefix(c.path, "/v1/") || c.auth != "Bearer server-token" {
			t.Errorf("unexpected request %s %s auth %q", c.method, c.path, c.auth)
		}
	}
}

func runRead(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func logLines(times ...string) string {
	lines := make([]map[string]string, 0, len(times))
	for _, ts := range times {
		lines = append(lines, map[string]string{"time": ts, "revision": "web--r2", "stream": "stdout", "line": "line " + ts})
	}
	b, _ := json.Marshal(map[string]any{"env": "dev", "app": "web", "lines": lines})
	return string(b)
}

func TestAppsCommand(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, errOut := runRead(f.deps(), "apps")
	if code != 0 {
		t.Fatalf("shipelle apps: %d %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "NAME TYPE ACCESS PROTECTED IMAGE REVISION HEALTH REPLICAS URL" {
		t.Fatalf("table %q", out)
	}
	if got := strings.Join(strings.Fields(lines[2]), " "); got != "web container private - sharedregistry.azurecr.io/web:1.2.0 web--r2 Healthy 2 https://web.dev.example.com" {
		t.Fatalf("web row %q", got)
	}
	if got := strings.Join(strings.Fields(lines[1]), " "); got != "api container internal - sharedregistry.azurecr.io/api:0.3.0 api--r1 unknown 0 internal" {
		t.Fatalf("api row %q", got)
	}
	if p := f.paths(); len(p) != 1 || p[0] != "GET /v1/apps" {
		t.Fatalf("requests %v", p)
	}
	f.checkOnlyServerReads(t)
}

func TestAppsEmpty(t *testing.T) {
	f := newFakeReadServer(t)
	f.apps = `{"env":"dev","apps":[]}`
	if code, out, _ := runRead(f.deps(), "apps"); code != 0 || out != "no apps in env dev\n" {
		t.Fatalf("empty: %d %q", code, out)
	}
	if code, out, _ := runRead(f.deps(), "apps", "--json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty json: %d %q", code, out)
	}
}

func TestAppsJSON(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, _ := runRead(f.deps(), "apps", "--json")
	var list []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &list) != nil || len(list) != 2 {
		t.Fatalf("json: %d %q", code, out)
	}
	for _, k := range []string{"name", "image", "revision", "health", "replicas", "url", "status"} {
		if _, ok := list[1][k]; !ok {
			t.Fatalf("json has no %s: %v", k, list[1])
		}
	}
	if list[1]["name"] != "web" || list[1]["replicas"] != float64(2) {
		t.Fatalf("json row %v", list[1])
	}
}

func TestAppsRefusesOtherEnv(t *testing.T) {
	f := newFakeReadServer(t)
	if code, _, errOut := runRead(f.deps(), "apps", "--env", "prd"); code != 1 || !strings.Contains(errOut, `says it is environment "dev", not "prd"`) {
		t.Fatalf("prd: %d %q", code, errOut)
	}
	if p := f.paths(); len(p) != 0 {
		t.Fatalf("requests made: %v", p)
	}
}

func TestStatusCommand(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, errOut := runRead(f.deps(), "status", "web")
	if code != 0 {
		t.Fatalf("status: %d %s", code, errOut)
	}
	for _, want := range []string{"access       private", "identity     p-web", "identities   box-agent, pull-agent", "url          https://web.dev.example.com", "last deploy  2026-11-22T06:00:00Z", "REVISION", "web--r2", "90%", "web--r1", "10%", "Healthy"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output has no %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "web--r2") > strings.Index(out, "web--r1") {
		t.Fatalf("newest revision not first:\n%s", out)
	}
	if p := f.paths(); len(p) != 1 || p[0] != "GET /v1/apps/web" {
		t.Fatalf("requests %v", p)
	}
	f.checkOnlyServerReads(t)
}

func TestStatusJSON(t *testing.T) {
	f := newFakeReadServer(t)
	code, out, _ := runRead(f.deps(), "status", "web", "--json")
	var st struct {
		Name       string `json:"name"`
		URL        string `json:"url"`
		LastDeploy string `json:"lastDeploy"`
		Revisions  []struct {
			Name    string `json:"name"`
			Traffic int    `json:"traffic"`
		} `json:"revisions"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil || st.Name != "web" || len(st.Revisions) != 2 || st.Revisions[0].Traffic != 90 || st.LastDeploy != "2026-11-22T06:00:00Z" {
		t.Fatalf("json: %d %q", code, out)
	}
}

func TestStatusUnknownApp(t *testing.T) {
	f := newFakeReadServer(t)
	if code, _, errOut := runRead(f.deps(), "status", "orders"); code != 1 || !strings.Contains(errOut, "app orders not found in env dev") {
		t.Fatalf("unknown: %d %q", code, errOut)
	}
}

func TestStatusRefusesBadName(t *testing.T) {
	f := newFakeReadServer(t)
	for _, name := range []string{"Bad_Name", "../x", "a--b"} {
		if code, _, _ := runRead(f.deps(), "status", name); code != 2 {
			t.Fatalf("%q: code %d", name, code)
		}
	}
	if code, _, _ := runRead(f.deps(), "status"); code != 2 {
		t.Fatal("no app accepted")
	}
	if p := f.paths(); len(p) != 0 {
		t.Fatalf("requests made: %v", p)
	}
}

func (f *fakeReadServer) logQueries() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []url.Values
	for _, c := range f.calls {
		if strings.HasSuffix(c.path, "/logs") {
			out = append(out, c.query)
		}
	}
	return out
}

func TestLogsCommand(t *testing.T) {
	f := newFakeReadServer(t)
	f.logs = func(url.Values) (int, string) { return 200, logLines("2026-11-22T07:00:01Z", "2026-11-22T07:00:02Z") }
	code, out, errOut := runRead(f.deps(), "logs", "web", "--since", "30m", "--tail", "20")
	if code != 0 {
		t.Fatalf("logs: %d %s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "2026-11-22T07:00:01Z  web--r2  stdout  line") {
		t.Fatalf("lines %q", out)
	}
	q := f.logQueries()
	if len(q) != 1 || q[0].Get("after") != "2026-11-22T07:00:00Z" || q[0].Get("limit") != "20" {
		t.Fatalf("queries %v", q)
	}
	if p := f.paths(); len(p) != 2 || p[0] != "GET /v1/apps/web" || p[1] != "GET /v1/apps/web/logs" {
		t.Fatalf("requests %v", p)
	}
	f.checkOnlyServerReads(t)
}

func TestLogsFollow(t *testing.T) {
	f := newFakeReadServer(t)
	n := 0
	f.logs = func(q url.Values) (int, string) {
		n++
		if n == 1 {
			return 200, logLines("2026-11-22T07:00:01Z")
		}
		if q.Get("after") == "2026-11-22T07:00:01Z" {
			return 200, logLines("2026-11-22T07:00:05Z")
		}
		return 200, logLines()
	}
	polls := 0
	d := f.deps()
	d.wait = func(_ context.Context, interval time.Duration) bool {
		if interval != 2*time.Second {
			t.Errorf("interval %v", interval)
		}
		polls++
		return polls < 2
	}
	code, out, errOut := runRead(d, "logs", "web", "--follow", "--interval", "2s")
	if code != 0 {
		t.Fatalf("follow: %d %s", code, errOut)
	}
	q := f.logQueries()
	if len(q) != 2 || q[0].Get("after") != "2026-11-22T06:30:00Z" || q[1].Get("after") != "2026-11-22T07:00:01Z" {
		t.Fatalf("second poll does not start after the last line: %v", q)
	}
	if !strings.Contains(out, "07:00:01Z") || !strings.Contains(out, "07:00:05Z") {
		t.Fatalf("follow output %q", out)
	}
	f.checkOnlyServerReads(t)
}

func TestLogsJSON(t *testing.T) {
	f := newFakeReadServer(t)
	f.logs = func(url.Values) (int, string) { return 200, logLines("2026-11-22T07:00:01Z", "2026-11-22T07:00:02Z") }
	code, out, _ := runRead(f.deps(), "logs", "web", "--json")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 2 {
		t.Fatalf("json: %d %q", code, out)
	}
	var l struct {
		Time, Revision, Stream, Line string
	}
	if json.Unmarshal([]byte(lines[1]), &l) != nil || l.Revision != "web--r2" || l.Time != "2026-11-22T07:00:02Z" || l.Line != "line 2026-11-22T07:00:02Z" {
		t.Fatalf("json line %q", lines[1])
	}
}

func TestLogsNoLines(t *testing.T) {
	f := newFakeReadServer(t)
	if code, out, errOut := runRead(f.deps(), "logs", "web"); code != 0 || out != "" || errOut != "" {
		t.Fatalf("no lines: %d %q %q", code, out, errOut)
	}
}

func TestLogsUnknownApp(t *testing.T) {
	f := newFakeReadServer(t)
	if code, _, errOut := runRead(f.deps(), "logs", "orders"); code != 1 || !strings.Contains(errOut, "app orders not found in env dev") {
		t.Fatalf("unknown: %d %q", code, errOut)
	}
	if q := f.logQueries(); len(q) != 0 {
		t.Fatal("queried logs for an unknown app")
	}
}

func TestLogsUsageLimits(t *testing.T) {
	f := newFakeReadServer(t)
	for _, args := range [][]string{{"--tail", "1001"}, {"--tail", "0"}, {"--since", "25h"}, {"--since", "0s"}, {"--interval", "500ms"}} {
		if code, _, errOut := runRead(f.deps(), append([]string{"logs", "web"}, args...)...); code != 2 || !strings.Contains(errOut, "usage") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	if p := f.paths(); len(p) != 0 {
		t.Fatalf("requests made: %v", p)
	}
}

func TestLogsWindowFromClock(t *testing.T) {
	f := newFakeReadServer(t)
	if code, _, errOut := runRead(f.deps(), "logs", "web", "--since", "24h"); code != 0 {
		t.Fatalf("logs: %d %s", code, errOut)
	}
	if q := f.logQueries(); len(q) != 1 || q[0].Get("after") != "2026-11-21T07:30:00Z" || q[0].Get("limit") != "100" {
		t.Fatalf("window not from the injected clock: %v", q)
	}
}

func TestReadSignedOut(t *testing.T) {
	f := newFakeReadServer(t)
	d := f.deps()
	d.serverTokens = func() (auth.TokenSource, error) { return failingTokens{}, nil }
	reads := [][]string{{"apps"}, {"status", "web"}, {"logs", "web"}, {"db", "list"}, {"env"}}
	for _, args := range reads {
		if code, _, errOut := runRead(d, args...); code != 1 || !strings.Contains(errOut, "shipelle login") {
			t.Fatalf("%v signed out: %d %q", args, code, errOut)
		}
	}
	if p := f.paths(); len(p) != 0 {
		t.Fatalf("requests made signed out: %v", p)
	}
	f.fail, f.failBody = 401, `{"error":"token expired"}`
	for _, args := range reads {
		if code, _, errOut := runRead(f.deps(), args...); code != 1 || !strings.Contains(errOut, "shipelle login") {
			t.Fatalf("%v refused: %d %q", args, code, errOut)
		}
	}
}

func TestReadServerError(t *testing.T) {
	f := newFakeReadServer(t)
	f.fail, f.failBody = 502, `{"error":"the shipelle server's identity was refused by Azure"}`
	for _, args := range [][]string{{"apps"}, {"status", "web"}, {"logs", "web"}, {"db", "list"}, {"env"}, {"apps", "--json"}} {
		code, out, errOut := runRead(f.deps(), args...)
		if code != 1 || out != "" || !strings.Contains(errOut, "shipelle: shipelle server: the shipelle server's identity was refused by Azure") {
			t.Fatalf("%v: %d %q %q", args, code, out, errOut)
		}
	}
}

func TestReadOlderServer(t *testing.T) {
	f := newFakeReadServer(t)
	f.fail, f.failBody = 404, `404 page not found`
	if code, _, errOut := runRead(f.deps(), "db", "list"); code != 1 || !strings.Contains(errOut, "newer shipelle server release") {
		t.Fatalf("older server: %d %q", code, errOut)
	}
}

func TestAppsAndStatusShowEveryURL(t *testing.T) {
	f := newFakeReadServer(t)
	f.apps = `{"env":"dev","apps":[
		{"name":"shipelle","image":"reg/shipelle:1","revision":"shipelle--1","health":"Healthy","replicas":1,"url":"https://shipelle.env.example.com","urls":["https://shipelle.example.org","https://shipelle.env.example.com"],"access":"public","status":"Running"},
		{"name":"old","image":"reg/old:1","revision":"old--1","health":"Healthy","replicas":1,"url":"https://old.env.example","access":"public","status":"Running"}]}`
	f.statuses["shipelle"] = `{"env":"dev","app":{"name":"shipelle","image":"reg/shipelle:1","url":"https://shipelle.env.example.com","urls":["https://shipelle.example.org","https://shipelle.env.example.com"],"access":"public","lastDeploy":"2026-11-22T06:00:00Z","revisions":[]}}`
	code, out, _ := runRead(f.deps(), "apps")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 3 || !strings.HasSuffix(strings.Join(strings.Fields(lines[2]), " "), "https://shipelle.example.org https://shipelle.env.example.com") {
		t.Fatalf("apps: %d %q", code, out)
	}
	if !strings.HasSuffix(strings.Join(strings.Fields(lines[1]), " "), " https://old.env.example") {
		t.Fatalf("a server without urls falls back to url: %q", lines[1])
	}
	code, out, _ = runRead(f.deps(), "status", "shipelle")
	if code != 0 || !strings.Contains(out, "url          https://shipelle.example.org\nurl          https://shipelle.env.example.com\n") {
		t.Fatalf("status: %d %q", code, out)
	}
	code, out, _ = runRead(f.deps(), "apps", "--json")
	var list []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &list) != nil || fmt.Sprint(list[0]["urls"]) != "[https://shipelle.example.org https://shipelle.env.example.com]" {
		t.Fatalf("apps --json: %d %q", code, out)
	}
	code, out, _ = runRead(f.deps(), "status", "shipelle", "--json")
	var st map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil || fmt.Sprint(st["urls"]) != "[https://shipelle.example.org https://shipelle.env.example.com]" {
		t.Fatalf("status --json: %d %q", code, out)
	}
}

func TestStatusProvisioning(t *testing.T) {
	f := newFakeReadServer(t)
	f.statuses["web"] = strings.Replace(webStatus, `"lastDeploy"`, `"provisioning":{"state":"Failed","since":"2026-11-22T07:00:00Z","stuck":true,"note":"Azure's last change to web failed: shipelle restart web re-applies its scale; shipelle deploy re-applies the whole app"},"lastDeploy"`, 1)
	code, out, errOut := runCmd(f.deps(), "status", "web")
	if code != 0 || !strings.Contains(out, "provisioning Failed (last change 2026-11-22T07:00:00Z)\n") || !strings.Contains(out, "warning      Azure's last change to web failed: shipelle restart web re-applies its scale") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	f.statuses["web"] = strings.Replace(webStatus, `"lastDeploy"`, `"provisioning":{"state":"Succeeded","since":"2026-11-22T07:00:00Z","stuck":false},"lastDeploy"`, 1)
	if code, out, _ := runCmd(f.deps(), "status", "web"); code != 0 || !strings.Contains(out, "provisioning Succeeded") || strings.Contains(out, "warning") {
		t.Fatalf("succeeded: %d %q", code, out)
	}
	f.statuses["web"] = webStatus
	if code, out, _ := runCmd(f.deps(), "status", "web"); code != 0 || strings.Contains(out, "provisioning") {
		t.Fatalf("an older shipelle server: %d %q", code, out)
	}
}

func TestStatusConcurrency(t *testing.T) {
	f := newFakeReadServer(t)
	if code, out, _ := runCmd(f.deps(), "status", "web"); code != 0 || strings.Contains(out, "requests") {
		t.Fatalf("no limit: %d %q", code, out)
	}
	f.statuses["web"] = strings.Replace(webStatus, `"lastDeploy"`, `"concurrency":50,"lastDeploy"`, 1)
	if code, out, _ := runCmd(f.deps(), "status", "web"); code != 0 || !strings.Contains(out, "requests     50 at once per replica\n") {
		t.Fatalf("limit: %d %q", code, out)
	}
	if code, out, _ := runCmd(f.deps(), "status", "web", "--json"); code != 0 || !strings.Contains(out, `"concurrency": 50`) {
		t.Fatalf("limit as json: %d %q", code, out)
	}
}

func TestProtectedAppsShown(t *testing.T) {
	f := newFakeReadServer(t)
	f.apps = `{"env":"dev","apps":[{"name":"shipelle","image":"i","revision":"shipelle--r1","health":"Healthy","replicas":1,"access":"public","protected":true,"protectedBy":"the shipelle server itself"}]}`
	f.statuses["shipelle"] = `{"env":"dev","app":{"name":"shipelle","image":"i","access":"public","protected":true,"protectedBy":"the shipelle server itself","revisions":[]}}`
	code, out, errOut := runRead(f.deps(), "apps")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 2 || strings.Fields(lines[1])[3] != "yes" {
		t.Fatalf("apps: %d %q %q", code, out, errOut)
	}
	code, out, _ = runRead(f.deps(), "apps", "--json")
	if code != 0 || !strings.Contains(out, `"protected": true`) || !strings.Contains(out, `"protectedBy": "the shipelle server itself"`) {
		t.Fatalf("apps json: %d %q", code, out)
	}
	code, out, _ = runRead(f.deps(), "status", "shipelle")
	if code != 0 || !strings.Contains(out, "protected    yes (the shipelle server itself)") {
		t.Fatalf("status: %d %q", code, out)
	}
	code, out, _ = runRead(f.deps(), "status", "web")
	if code != 0 || strings.Contains(out, "protected") {
		t.Fatalf("unprotected status: %d %q", code, out)
	}
}

func TestAppsJSONTags(t *testing.T) {
	f := newFakeReadServer(t)
	f.apps = `{"env":"dev","apps":[{"name":"web","image":"reg/web:1","revision":"web--1","health":"Healthy","replicas":1,"access":"public","status":"Running","tags":{"group":"acme","team":"platform"}},{"name":"api","image":"reg/api:1","revision":"api--1","health":"Healthy","replicas":1,"access":"internal","status":"Running"}]}`
	code, out, _ := runRead(f.deps(), "apps", "--json")
	var list []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &list) != nil || len(list) != 2 {
		t.Fatalf("json: %d %q", code, out)
	}
	if fmt.Sprint(list[0]["tags"]) != "map[group:acme team:platform]" {
		t.Fatalf("web tags: %v", list[0]["tags"])
	}
	if _, ok := list[1]["tags"]; ok {
		t.Fatalf("api has no tags, yet json shows %v", list[1]["tags"])
	}
}
