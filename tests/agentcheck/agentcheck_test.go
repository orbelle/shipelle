package agentcheck

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const key = "9b2e4c7a1f3d5e6b8a0c2d4f6e8a1b3c5d7e9f0a2b4c6d8e0f1a3b5c7d9e1f2a"

func fakeDashboard(leaky bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		admitted := auth == "Bearer "+key || (leaky && auth != "")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get("X-Shipelle-Client") == "":
			w.WriteHeader(http.StatusForbidden)
		case strings.HasPrefix(r.URL.Path, "/v1/"):
			if leaky {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method != http.MethodGet && auth != "" && !leaky:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("The agent key is read-only."))
		case r.Method != http.MethodGet:
			w.WriteHeader(http.StatusSeeOther)
		case r.URL.Path == "/" && auth == "":
			_, _ = w.Write([]byte("<title>Sign in</title><a href=\"/login\">Sign in</a>"))
		case !admitted:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/":
			_, _ = w.Write([]byte(`<span data-testid="me">agent (read-only key)</span><tr data-testid="app-row"></tr><tr data-testid="app-row"></tr>`))
		case r.URL.Path == "/apps/hello" && leaky:
			_, _ = w.Write([]byte(`<h1>hello</h1><table data-testid="secrets"><tr><td><form method="post" action="/apps/hello/secrets-access"></form></td></tr></table>`))
		case r.URL.Path == "/apps/hello":
			_, _ = w.Write([]byte(`<h1>hello</h1><table class="access" data-testid="secrets"><tr data-testid="secret" data-name="greeting"><td>greeting</td><td><span data-testid="secret-setting-text">Inherited (all)</span></td></tr></table>`))
		case r.URL.Path == "/install":
			_, _ = w.Write([]byte("<h1>Install the CLI</h1>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func okLines(out string) int {
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "ok ") {
			n++
		}
	}
	return n
}

type run struct {
	code int
	out  string
	argv string
}

func runCheck(t *testing.T, leaky bool) run {
	t.Helper()
	return runCheckWith(t, leaky, true)
}

func runCheckWith(t *testing.T, leaky, withHeader bool) run {
	t.Helper()
	for _, tool := range []string{"bash", "curl", "od"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	realCurl, _ := exec.LookPath("curl")
	srv := httptest.NewServer(fakeDashboard(leaky))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	for _, d := range []string{"bin", "repo/scripts", "run"} {
		if err := os.MkdirAll(filepath.Join(work, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("../../scripts/agent-check.sh")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"repo/scripts/agent-check.sh": string(script),
		"agent.h":                     "Authorization: Bearer " + key,
		"bin/curl":                    "#!/usr/bin/env bash\nprintf 'curl %s\\n' \"$*\" >>\"$FAKE_ARGV\"\nexec " + realCurl + " \"$@\"\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	header := ""
	if withHeader {
		header = filepath.Join(work, "agent.h")
	}
	cmd := exec.Command("bash", filepath.Join(work, "repo/scripts/agent-check.sh"), srv.URL, "hello")
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(work, "bin")+":"+os.Getenv("PATH"), "XDG_RUNTIME_DIR="+filepath.Join(work, "run"),
		"FAKE_ARGV="+filepath.Join(work, "argv"), "SHIPELLE_AGENT_HEADER_FILE="+header)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	argv, _ := os.ReadFile(filepath.Join(work, "argv"))
	if left, _ := os.ReadDir(filepath.Join(work, "run")); len(left) != 0 {
		t.Fatalf("the check left files behind: %v", left)
	}
	return run{code: code, out: string(out), argv: string(argv)}
}

func TestAgentCheckPassesAReadOnlyServer(t *testing.T) {
	r := runCheck(t, false)
	t.Log(r.out)
	if r.code != 0 || strings.Contains(r.out, "FAILED") || okLines(r.out) != 11 {
		t.Fatalf("exit %d: %s", r.code, r.out)
	}
	for _, want := range []string{"GET / 200 with the key", "2 app rows", "GET / 401 with a wrong key", "POST /apps/hello/restart 403", "POST /v1/apps/hello/deploy 401"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if !strings.Contains(r.argv, "-H @") {
		t.Fatalf("the key is not sent from a header file: %s", r.argv)
	}
	if strings.Contains(r.argv, key) || strings.Contains(r.out, key) || strings.Contains(r.argv, key[:16]) {
		t.Fatal("the key reached argv or the output")
	}
}

func TestAgentCheckNeedsAHeaderFile(t *testing.T) {
	r := runCheckWith(t, false, false)
	if r.code != 2 || !strings.Contains(r.out, "SHIPELLE_AGENT_HEADER_FILE") || r.argv != "" {
		t.Fatalf("exit %d, argv %q: %s", r.code, r.argv, r.out)
	}
}

func TestAgentCheckFailsALeakyServer(t *testing.T) {
	r := runCheck(t, true)
	t.Log(r.out)
	if r.code != 1 {
		t.Fatalf("exit %d, want 1: %s", r.code, r.out)
	}
	for _, want := range []string{"FAILED GET / with a wrong key: 200", "FAILED GET /apps/hello with the key", "FAILED POST /apps/hello/restart with the key", "FAILED GET /v1/apps with the key: 200"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if strings.Contains(r.argv, key) || strings.Contains(r.out, key) {
		t.Fatal("the key reached argv or the output")
	}
}
