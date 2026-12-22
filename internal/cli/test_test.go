package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

type fakeTests struct {
	mu       sync.Mutex
	verdicts map[string][]string
	polls    map[string]int
	requests []string
	startErr int
	off      map[string]bool
	srv      *httptest.Server
}

func newFakeTests(t *testing.T, verdicts map[string][]string) *fakeTests {
	f := &fakeTests{verdicts: verdicts, polls: map[string]int{}}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) < 4 || parts[1] != "tests" {
			w.WriteHeader(404)
			return
		}
		test := parts[2]
		switch {
		case r.Method == "POST" && parts[3] == "start":
			if f.off[test] {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"code":"test_not_configured","error":"the ` + test + ` test is not configured in env dev: a setting is unset on the shipelle server"}`))
				return
			}
			if f.startErr != 0 {
				w.WriteHeader(f.startErr)
				_, _ = w.Write([]byte(`{"error":"caller is not in the developers group"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"test": test, "job": "dev-" + test + "-job", "execution": "dev-" + test + "-job-x1"})
		case r.Method == "GET" && parts[3] == "runs":
			seq := f.verdicts[test]
			i := f.polls[test]
			if i >= len(seq) {
				i = len(seq) - 1
			}
			f.polls[test]++
			v := seq[i]
			status := map[string]string{"running": "Running", "waiting-logs": "Succeeded", "pass": "Succeeded", "fail": "Failed"}[v]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"test": test, "job": "dev-" + test + "-job", "execution": parts[4], "status": status,
				"lines": []string{test + ": line"}, "verdict": v, "reason": "because " + v,
			})
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeTests) deps() (deps, *int) {
	waits := 0
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL + "/"}
	clock := time.Date(2026, 11, 23, 6, 0, 0, 0, time.UTC)
	return deps{
		stdin:  strings.NewReader(""),
		http:   f.srv.Client(),
		getenv: func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) {
			return auth.Static("server-token"), nil
		},
		now: func() time.Time { return clock },
		wait: func(_ context.Context, d time.Duration) bool {
			waits++
			clock = clock.Add(d)
			return true
		},
	}, &waits
}

func runTest(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, append([]string{"test"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestTestAllPass(t *testing.T) {
	f := newFakeTests(t, map[string][]string{
		"smoke":     {"running", "waiting-logs", "pass"},
		"isolation": {"running", "pass"},
		"control":   {"pass"},
	})
	d, waits := f.deps()
	code, out, errOut := runTest(d)
	if code != 0 || !strings.Contains(out, "shipelle test: 3 passed in env dev") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	for _, want := range []string{"smoke: started dev-smoke-job-x1", "smoke: PASS (dev-smoke-job-x1 Succeeded): because pass", "    smoke: line", "control: PASS"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	starts := []string{}
	for _, r := range f.requests {
		if strings.HasSuffix(r, "/start") {
			starts = append(starts, r)
		}
	}
	if strings.Join(starts, ",") != "POST /v1/tests/smoke/start,POST /v1/tests/isolation/start,POST /v1/tests/control/start" {
		t.Fatalf("order: %v", starts)
	}
	if *waits != 3 {
		t.Fatalf("waits %d, want 3", *waits)
	}
}

func TestTestFailureExitsOne(t *testing.T) {
	f := newFakeTests(t, map[string][]string{"smoke": {"pass"}, "isolation": {"fail"}, "control": {"pass"}})
	d, _ := f.deps()
	code, out, _ := runTest(d, "--json")
	var res struct {
		Env     string   `json:"env"`
		Passed  bool     `json:"passed"`
		Failed  []string `json:"failed"`
		Results []struct {
			Test    string `json:"test"`
			Verdict string `json:"verdict"`
		} `json:"results"`
	}
	if code != 1 || json.Unmarshal([]byte(out), &res) != nil || res.Passed || strings.Join(res.Failed, ",") != "isolation" || len(res.Results) != 3 || res.Env != "dev" {
		t.Fatalf("%d %s", code, out)
	}
}

func TestTestTimeout(t *testing.T) {
	f := newFakeTests(t, map[string][]string{"smoke": {"running"}})
	d, waits := f.deps()
	code, out, _ := runTest(d, "--only", "smoke", "--timeout", "1m")
	if code != 1 || !strings.Contains(out, "smoke: FAIL") || !strings.Contains(out, "no verdict within 1m0s") || *waits != 6 {
		t.Fatalf("%d %q waits %d", code, out, *waits)
	}
}

func TestTestOnlyAndUsage(t *testing.T) {
	f := newFakeTests(t, map[string][]string{"control": {"pass"}, "smoke": {"pass"}})
	d, _ := f.deps()
	code, out, _ := runTest(d, "--only", "control,smoke")
	if code != 0 || strings.Index(out, "smoke: PASS") > strings.Index(out, "control: PASS") || strings.Contains(out, "isolation") {
		t.Fatalf("only: %d %q", code, out)
	}
	for _, args := range [][]string{{"--only", "bogus"}, {"extra"}, {"--timeout", "0s"}} {
		if code, _, _ := runTest(d, args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestTestStartRefused(t *testing.T) {
	f := newFakeTests(t, map[string][]string{"smoke": {"pass"}})
	f.startErr = 403
	d, _ := f.deps()
	code, out, _ := runTest(d, "--only", "smoke")
	if code != 1 || !strings.Contains(out, "could not start") || !strings.Contains(out, "developers group") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestTestSaysWhatIsNotConfigured(t *testing.T) {
	f := newFakeTests(t, map[string][]string{"smoke": {"pass"}})
	f.off = map[string]bool{"isolation": true, "control": true}
	d, _ := f.deps()
	code, out, _ := runTest(d)
	for _, want := range []string{"smoke: PASS", "isolation: NOT CONFIGURED: the isolation test is not configured", "control: NOT CONFIGURED", "shipelle test: 1 passed in env dev, not configured isolation, control"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if code != 1 {
		t.Errorf("exit %d with tests that did not run", code)
	}
	if code, out, _ := runTest(d, "--only", "smoke"); code != 0 || !strings.Contains(out, "shipelle test: 1 passed in env dev") {
		t.Errorf("only the configured one: %d %s", code, out)
	}
	f.off["smoke"] = true
	code, out, _ = runTest(d)
	if code != 1 || !strings.Contains(out, "shipelle test: none is configured in env dev") || strings.Contains(out, "PASS") || strings.Contains(out, " passed") {
		t.Errorf("none: %d %s", code, out)
	}
	code, out, _ = runTest(d, "--json")
	var res struct {
		Passed        bool     `json:"passed"`
		Failed        []string `json:"failed"`
		NotConfigured []string `json:"notConfigured"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 1 || res.Passed || len(res.Failed) != 0 || strings.Join(res.NotConfigured, ",") != "smoke,isolation,control" {
		t.Errorf("json: %d %s %v", code, out, err)
	}
}
