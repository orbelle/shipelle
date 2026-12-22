package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

type fakeAccessServer struct {
	mu       sync.Mutex
	srv      *httptest.Server
	env      map[string]string
	requests []string
	agents   []string
	bodies   []string
	marked   []string
	refuse   bool
}

func newFakeAccessServer(t *testing.T) *fakeAccessServer {
	f := &fakeAccessServer{}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		f.agents = append(f.agents, r.Header.Get("X-Shipelle-Agent"))
		f.bodies = append(f.bodies, string(b))
		switch {
		case strings.HasSuffix(r.URL.Path, "/secrets-access") && r.Method == http.MethodPut:
			if f.refuse {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":"an agent (claude-code) may mark secrets operator only but never open them to agents again: a person does that"}`))
				return
			}
			var ch struct {
				OperatorOnly []string `json:"operator_only"`
			}
			_ = json.Unmarshal(b, &ch)
			f.marked = append(f.marked, ch.OperatorOnly...)
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "web", "default": "all", "operator_only": f.marked})
		case strings.HasSuffix(r.URL.Path, "/secrets-access"):
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "web", "default": "operator", "operator_only": []string{"billing-key"}})
		case r.URL.Path == "/v1/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "caller": "dev@example.com", "agent": r.Header.Get("X-Shipelle-Agent"), "effective": map[string]string{"agents": "deny", "by": "your setting"}, "user": map[string]string{"agents": "deny"}, "company": map[string]any{"default": "allow", "deny_all": false}, "admin": false, "admins": 1})
		case strings.HasSuffix(r.URL.Path, "/secrets-export"):
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "web", "secrets": []map[string]string{{"name": "database-url", "env": "DATABASE_URL", "value": "postgres://x"}}, "withheld": []string{"billing-key"}})
		case strings.HasPrefix(r.URL.Path, "/v1/apps/web/secrets/") && r.Method == http.MethodPut:
			w.WriteHeader(204)
		case r.URL.Path == "/v1/apps/web":
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": map[string]any{"name": "web"}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAccessServer) deps(stdin string) deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL + "/"}
	for k, v := range f.env {
		env[k] = v
	}
	return deps{
		stdin:        strings.NewReader(stdin),
		http:         f.srv.Client(),
		getenv:       func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) { return auth.Static("server-token"), nil },
	}
}

func TestAgentOf(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, ""},
		{map[string]string{"CLAUDECODE": "1"}, "claude-code"},
		{map[string]string{"CURSOR_AGENT": "1"}, "cursor"},
		{map[string]string{"GEMINI_CLI": "1"}, "gemini"},
		{map[string]string{"CODEX_SANDBOX": "seatbelt"}, "codex"},
		{map[string]string{"SATELLE_SESSION": "abc"}, "satelle"},
		{map[string]string{"AI_AGENT": "Aider"}, "aider"},
		{map[string]string{"SHIPELLE_AGENT": "my bot!", "CLAUDECODE": "1"}, "agent"},
		{map[string]string{"CLAUDECODE": "0"}, ""},
	}
	for _, c := range cases {
		if got := agentOf(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("agentOf(%v) = %q, want %q", c.env, got, c.want)
		}
	}
}

func TestSecretsAccess(t *testing.T) {
	f := newFakeAccessServer(t)
	f.env = map[string]string{"CLAUDECODE": "1"}
	code, out, errOut := runCmd(f.deps(""), "secrets", "access", "web")
	if code != 0 || !strings.Contains(out, "default operator only") || !strings.Contains(out, "operator only: billing-key") {
		t.Fatalf("show: %d %q %q", code, out, errOut)
	}
	if f.agents[0] != "claude-code" {
		t.Fatalf("the agent marker was not sent: %v", f.agents)
	}
	code, out, errOut = runCmd(f.deps(""), "secrets", "access", "web", "BILLING_KEY", "--operator-only", "--json")
	if code != 0 || f.bodies[len(f.bodies)-1] != `{"operator_only":["billing-key"]}` || !strings.Contains(out, `"operator_only": [`) {
		t.Fatalf("mark: %d %q %q %v", code, out, errOut, f.bodies)
	}
	f.refuse = true
	code, _, errOut = runCmd(f.deps(""), "secrets", "access", "web", "BILLING_KEY", "--all")
	if code != 1 || !strings.Contains(errOut, "a person does that") {
		t.Fatalf("refused open: %d %q", code, errOut)
	}
	code, _, _ = runCmd(f.deps(""), "secrets", "access", "--global", "--default", "operator-only")
	if code != 1 || f.requests[len(f.requests)-1] != "PUT /v1/secrets-access" || f.bodies[len(f.bodies)-1] != `{"default":"operator"}` {
		t.Fatalf("global default: %d %v %v", code, f.requests, f.bodies)
	}
	for _, args := range [][]string{{"secrets", "access"}, {"secrets", "access", "web", "KEY"}, {"secrets", "access", "web", "KEY", "--all", "--operator-only"}, {"secrets", "access", "web", "--default", "some"}, {"secrets", "access", "web", "--operator-only"}} {
		if code, _, _ := runCmd(f.deps(""), args...); code != 2 {
			t.Errorf("%v: %d, want 2", args, code)
		}
	}
}

func TestSecretsSetOperatorOnly(t *testing.T) {
	f := newFakeAccessServer(t)
	code, out, errOut := runCmd(f.deps("sk-value"), "secrets", "set", "web", "BILLING_KEY", "--operator-only", "--stage")
	if code != 0 {
		t.Fatalf("set: %d %q %q", code, out, errOut)
	}
	want := []string{"PUT /v1/apps/web/secrets-access", "PUT /v1/apps/web/secrets/billing-key"}
	if len(f.requests) < 2 || f.requests[0] != want[0] || f.requests[1] != want[1] {
		t.Fatalf("the mark must come before the value: %v", f.requests)
	}
	if f.agents[0] != "" {
		t.Fatalf("a person's run sent an agent marker: %v", f.agents)
	}
	if strings.Contains(strings.Join(f.bodies[:1], ""), "sk-value") {
		t.Fatal("the value went to the access call")
	}
}

func TestSecretsExportNamesWithheld(t *testing.T) {
	f := newFakeAccessServer(t)
	f.env = map[string]string{"CLAUDECODE": "1"}
	code, out, errOut := runCmd(f.deps(""), "secrets", "export", "web", "--reveal")
	if code != 0 || out != "DATABASE_URL=postgres://x\n" || !strings.Contains(errOut, "withheld from this agent run") || !strings.Contains(errOut, "billing-key") {
		t.Fatalf("export: %d %q %q", code, out, errOut)
	}
}

func TestSettingsCommand(t *testing.T) {
	f := newFakeAccessServer(t)
	f.env = map[string]string{"CLAUDECODE": "1"}
	code, out, errOut := runCmd(f.deps(""), "settings")
	if code != 0 || !strings.Contains(out, "denied, by your setting") || !strings.Contains(out, "claude-code") {
		t.Fatalf("settings: %d %q %q", code, out, errOut)
	}
	code, out, _ = runCmd(f.deps(""), "settings", "--json")
	var v map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v["agent"] != "claude-code" {
		t.Fatalf("settings --json: %d %q", code, out)
	}
	if code, _, _ := runCmd(f.deps(""), "settings", "extra"); code != 2 {
		t.Fatalf("settings with an argument: %d", code)
	}
}
