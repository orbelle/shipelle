package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

const testWorkspace = "66666666-7777-8888-9999-000000000000"

type fakeJobs struct {
	mu         sync.Mutex
	starts     []string
	bodies     []string
	status     map[string]string
	logs       map[string][]string
	queries    []string
	noControl  bool
	n          int
	srv        *httptest.Server
	missingJob string
}

func newFakeJobs(t *testing.T) *fakeJobs {
	f := &fakeJobs{status: map[string]string{}, logs: map[string][]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/v1/workspaces/") {
			var body struct {
				Query string `json:"query"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.queries = append(f.queries, body.Query)
			var rows [][]any
			for ex, lines := range f.logs {
				if strings.Contains(body.Query, "startswith '"+ex+"'") {
					for _, l := range lines {
						rows = append(rows, []any{"2026-11-23T06:00:00Z", l})
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tables": []any{map[string]any{
				"columns": []any{map[string]string{"name": "TimeGenerated"}, map[string]string{"name": "Log_s"}},
				"rows":    rows,
			}}})
			return
		}
		if r.Header.Get("Authorization") != "Bearer arm-tok" {
			w.WriteHeader(401)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, armRG)
		if rel == "/providers/Microsoft.App/managedEnvironments" {
			_, _ = w.Write([]byte(`{"value":[{"properties":{"appLogsConfiguration":{"logAnalyticsConfiguration":{"customerId":"` + testWorkspace + `"}}}}]}`))
			return
		}
		rest, ok := strings.CutPrefix(rel, "/providers/Microsoft.App/jobs/")
		if !ok {
			w.WriteHeader(404)
			return
		}
		parts := strings.Split(rest, "/")
		job := parts[0]
		if job == f.missingJob || (job != "dev-smoke-job" && job != "dev-isolation-job") {
			w.WriteHeader(404)
			return
		}
		switch {
		case r.Method == "GET" && len(parts) == 1:
			env := `{"name":"ISOLATION_CONTROL","value":"0"},`
			if f.noControl {
				env = ""
			}
			_, _ = w.Write([]byte(`{"name":"` + job + `","properties":{"template":{"containers":[{"name":"isolation","image":"sharedregistry.azurecr.io/isolation:1","resources":{"cpu":0.25,"memory":"0.5Gi"},"env":[` + env + `{"name":"KEEP","value":"me"}]}]}}}`))
		case r.Method == "POST" && len(parts) == 2 && parts[1] == "start":
			b, _ := io.ReadAll(r.Body)
			f.n++
			name := fmt.Sprintf("%s-run%d", job, f.n)
			f.starts = append(f.starts, job)
			f.bodies = append(f.bodies, string(b))
			f.status[name] = "Running"
			w.WriteHeader(202)
			_, _ = w.Write([]byte(`{"name":"` + name + `","id":"x"}`))
		case r.Method == "GET" && len(parts) == 3 && parts[1] == "executions":
			st, ok := f.status[parts[2]]
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write([]byte(`{"name":"` + parts[2] + `","properties":{"status":"` + st + `","startTime":"2026-11-23T06:00:00Z"}}`))
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newTestsAPI(t *testing.T) (*apiEnv, *fakeJobs) {
	is := newIssuer(t)
	fj := newFakeJobs(t)
	logs := &bytes.Buffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "sub", "rg"
	s := &Server{
		Env:   "dev",
		Auth:  NewAuthenticator(cfg, is.srv.Client()),
		ARM:   arm.Client{BaseURL: fj.srv.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: fj.srv.Client()},
		Logs:  loganalytics.Client{BaseURL: fj.srv.URL, Tokens: staticTokens("logs-tok"), HTTP: fj.srv.Client()},
		Tests: Tests{SmokeJob: "dev-smoke-job", IsolationJob: "dev-isolation-job"},
		Log:   slog.New(slog.NewJSONHandler(logs, nil)),
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{is: is, srv: srv, logs: logs}, fj
}

func startedExecution(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		Execution string `json:"execution"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Execution == "" {
		t.Fatalf("start response: %s", body)
	}
	return out.Execution
}

func TestTestStartOverridesControl(t *testing.T) {
	t.Parallel()
	e, fj := newTestsAPI(t)
	tok := e.is.sign("k1", claims(nil))
	code, body := e.call(t, "POST", "/v1/tests/smoke/start", tok, "")
	if code != 200 || startedExecution(t, body) != "dev-smoke-job-run1" || fj.bodies[0] != "" {
		t.Fatalf("smoke start: %d %s body %q", code, body, fj.bodies)
	}
	for i, c := range []struct{ test, value string }{{"isolation", "0"}, {"control", "1"}} {
		code, body := e.call(t, "POST", "/v1/tests/"+c.test+"/start", tok, "")
		if code != 200 || fj.starts[i+1] != "dev-isolation-job" {
			t.Fatalf("%s start: %d %s %v", c.test, code, body, fj.starts)
		}
		var sent struct {
			Containers []struct {
				Name      string           `json:"name"`
				Image     string           `json:"image"`
				Resources map[string]any   `json:"resources"`
				Env       []map[string]any `json:"env"`
			} `json:"containers"`
		}
		if err := json.Unmarshal([]byte(fj.bodies[i+1]), &sent); err != nil || len(sent.Containers) != 1 {
			t.Fatalf("%s body: %s", c.test, fj.bodies[i+1])
		}
		ct := sent.Containers[0]
		if ct.Image != "sharedregistry.azurecr.io/isolation:1" || ct.Resources["memory"] != "0.5Gi" || len(ct.Env) != 2 {
			t.Fatalf("%s template not kept: %s", c.test, fj.bodies[i+1])
		}
		if ct.Env[0]["name"] != "ISOLATION_CONTROL" || ct.Env[0]["value"] != c.value || ct.Env[1]["value"] != "me" {
			t.Fatalf("%s env: %v", c.test, ct.Env)
		}
	}
	logs := e.logs.String()
	for _, want := range []string{`"msg":"test.start","caller":"dev@example.com"`, `"test":"control","job":"dev-isolation-job","execution":"dev-isolation-job-run3","control":"1"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	fj.noControl = true
	n := len(fj.starts)
	if code, body := e.call(t, "POST", "/v1/tests/control/start", tok, ""); code != 409 || !strings.Contains(body, "ISOLATION_CONTROL") || len(fj.starts) != n {
		t.Fatalf("no ISOLATION_CONTROL: %d %s", code, body)
	}
	if code, _ := e.call(t, "POST", "/v1/tests/other/start", tok, ""); code != 404 {
		t.Fatal("unknown test")
	}
	fj.missingJob = "dev-smoke-job"
	if code, body := e.call(t, "POST", "/v1/tests/smoke/start", tok, ""); code != 404 || !strings.Contains(body, "not found in env dev") {
		t.Fatalf("missing job: %d %s", code, body)
	}
}

func TestTestAccess(t *testing.T) {
	t.Parallel()
	e, fj := newTestsAPI(t)
	viewer := e.is.sign("k1", claims(outsider))
	noEmail := e.is.sign("k1", claims(func(c jwt.MapClaims) { delete(c, "email") }))
	for _, tok := range []string{viewer, noEmail} {
		if code, _ := e.call(t, "POST", "/v1/tests/smoke/start", tok, ""); code != 403 {
			t.Fatalf("start allowed: %d", code)
		}
		if code, _ := e.call(t, "GET", "/v1/tests/smoke/runs/dev-smoke-job-run1", tok, ""); code != 403 {
			t.Fatalf("run read allowed: %d", code)
		}
	}
	if code, _ := e.call(t, "POST", "/v1/tests/smoke/start", "", ""); code != 401 {
		t.Fatal("anonymous start")
	}
	if len(fj.starts) != 0 {
		t.Fatalf("a refused caller started a job: %v", fj.starts)
	}
}

func TestTestVerdicts(t *testing.T) {
	t.Parallel()
	e, fj := newTestsAPI(t)
	tok := e.is.sign("k1", claims(nil))
	run := func(test, status string, lines ...string) (string, string) {
		t.Helper()
		_, body := e.call(t, "POST", "/v1/tests/"+test+"/start", tok, "")
		ex := startedExecution(t, body)
		fj.mu.Lock()
		fj.status[ex] = status
		fj.logs[ex] = lines
		fj.mu.Unlock()
		code, body := e.call(t, "GET", "/v1/tests/"+test+"/runs/"+ex, tok, "")
		if code != 200 {
			t.Fatalf("%s run: %d %s", test, code, body)
		}
		var out struct {
			Verdict string   `json:"verdict"`
			Reason  string   `json:"reason"`
			Lines   []string `json:"lines"`
		}
		_ = json.Unmarshal([]byte(body), &out)
		return out.Verdict, out.Reason
	}
	cases := []struct {
		test, status string
		lines        []string
		want         string
	}{
		{"smoke", "Running", nil, "running"},
		{"smoke", "Succeeded", nil, "waiting-logs"},
		{"smoke", "Succeeded", []string{"smoke: vault ok", "smoke: all checks passed"}, "pass"},
		{"smoke", "Failed", []string{"smoke: all checks passed"}, "fail"},
		{"smoke", "Succeeded", []string{"smoke: FAIL vault"}, "fail"},
		{"isolation", "Succeeded", []string{"isolation: probing"}, "waiting-logs"},
		{"isolation", "Succeeded", []string{"isolation: result: all refused"}, "pass"},
		{"isolation", "Succeeded", []string{"isolation: result: 1 reached"}, "fail"},
		{"isolation", "Failed", []string{"isolation: result: all refused"}, "fail"},
		{"control", "Failed", []string{"isolation: FAIL reached: control"}, "pass"},
		{"control", "Succeeded", []string{"isolation: result: all refused"}, "fail"},
		{"control", "Failed", nil, "waiting-logs"},
		{"control", "Failed", []string{"isolation: result: all refused"}, "fail"},
	}
	for _, c := range cases {
		if got, reason := run(c.test, c.status, c.lines...); got != c.want {
			t.Errorf("%s %s %v: verdict %s (%s), want %s", c.test, c.status, c.lines, got, reason, c.want)
		}
	}
	for _, q := range fj.queries {
		if !strings.Contains(q, "ContainerGroupName_s startswith 'dev-") || !strings.Contains(q, "contains 'FAIL reached: control'") {
			t.Errorf("query: %s", q)
		}
	}
	if code, _ := e.call(t, "GET", "/v1/tests/smoke/runs/dev-isolation-job-run1", tok, ""); code != 400 {
		t.Fatal("an execution of another job")
	}
	if code, _ := e.call(t, "GET", "/v1/tests/smoke/runs/dev-smoke-job-nope", tok, ""); code != 404 {
		t.Fatal("unknown execution")
	}
}

func TestATestWithoutAJobIsNotConfigured(t *testing.T) {
	t.Parallel()
	e, az := newDeployAPI(t, "shipelle")
	tok := e.is.sign("k1", claims(nil))
	for test, setting := range map[string]string{"smoke": "SHIPELLE_SERVER_SMOKE_JOB", "isolation": "SHIPELLE_SERVER_ISOLATION_JOB", "control": "SHIPELLE_SERVER_ISOLATION_JOB"} {
		code, body := e.call(t, "POST", "/v1/tests/"+test+"/start", tok, "")
		if code != 409 || !strings.Contains(body, `"code":"test_not_configured"`) || !strings.Contains(body, "the "+test+" test is not configured in env dev: "+setting+" is unset") {
			t.Errorf("%s: %d %s", test, code, body)
		}
	}
	if len(az.Requests) != 0 {
		t.Fatalf("Azure was asked about a job nobody named: %+v", az.Requests)
	}
}
