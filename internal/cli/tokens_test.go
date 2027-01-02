package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeTokenServer struct {
	mu    sync.Mutex
	srv   *httptest.Server
	seen  []string
	auths []string
}

func newFakeTokenServer(t *testing.T) *fakeTokenServer {
	f := &fakeTokenServer{}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.Method+" "+r.URL.RequestURI())
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.mu.Unlock()
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/apps/hello/tokens":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "hello", "id": "0123456789abcdef", "name": b["name"], "scope": b["scope"], "logs": b["logs"], "token": "shipelledt_0123456789abcdef_SECRET", "created_by": "dev@example.com", "created": "2026-12-03T00:00:00Z", "expires": "2027-03-03T00:00:00Z", "expiry_asked": b["expiry"]})
		case r.Method == "GET" && r.URL.Path == "/v1/apps/hello/tokens":
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "hello", "tokens": []map[string]any{
				{"id": "0123456789abcdef", "name": "ci", "created_by": "dev@example.com", "created": "2026-12-03T00:00:00Z", "expires": "2027-03-03T00:00:00Z"},
				{"id": "abcdef0123456789", "name": "infisical", "scope": "secrets", "created_by": "dev@example.com", "created": "2026-12-04T00:00:00Z", "expires": "2027-03-04T00:00:00Z"},
				{"id": "00112233aabbccdd", "name": "gate", "scope": "deploy", "logs": true, "created_by": "dev@example.com", "created": "2026-12-05T00:00:00Z", "expires": "2027-03-05T00:00:00Z"},
				{"id": "fedcba9876543210", "name": "old", "created_by": "dev@example.com", "created": "2026-01-01T00:00:00Z", "expires": "2026-02-01T00:00:00Z", "expired": true},
			}})
		case r.Method == "DELETE" && r.URL.Path == "/v1/apps/hello/tokens/0123456789abcdef":
			_ = json.NewEncoder(w).Encode(map[string]any{"revoked": true})
		case r.Method == "POST" && r.URL.Path == "/v1/registry/token":
			repos := "apps/*"
			if a := r.URL.Query().Get("app"); a != "" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer shipelledt_") {
				repos = "apps/" + a
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"env": "dev", "registry": "exampleregistry.azurecr.io", "username": "shipellepush-1-abc", "password": "s3cret-push", "expires": "2026-11-30T07:00:00Z", "repositories": repos})
		case r.Method == "GET" && r.URL.Path == "/v1/apps/other":
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"a dev deploy token for app hello may only deploy, push images for, prove the health of and read the status of hello"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeTokenServer) deps(env map[string]string) deps {
	env["SHIPELLE_SERVER_URL"] = f.srv.URL
	return deps{stdin: strings.NewReader(""), http: f.srv.Client(), getenv: func(k string) string { return env[k] },
		configDir: func() (string, error) { return "/nonexistent-dev-config", nil }}
}

func TestTokensCreateListRevoke(t *testing.T) {
	f := newFakeTokenServer(t)
	d := f.deps(map[string]string{"SHIPELLE_TOKEN": "person-token"})
	code, out, errOut := runCmd(d, "tokens", "create", "hello", "--name", "ci", "--expiry", "30d")
	if code != 0 || out != "shipelledt_0123456789abcdef_SECRET\n" || !strings.Contains(errOut, "shown only now") || !strings.Contains(errOut, "SHIPELLE_API_TOKEN") || strings.Contains(errOut, "SECRET") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	code, out, _ = runCmd(d, "tokens", "list", "hello")
	if code != 0 || !strings.Contains(out, "0123456789abcdef") || !strings.Contains(out, "(expired)") || strings.Contains(out, "shipelledt_") {
		t.Fatalf("list: %d %q", code, out)
	}
	code, out, _ = runCmd(d, "tokens", "revoke", "hello", "0123456789abcdef")
	if code != 0 || !strings.Contains(out, "revoked deploy token 0123456789abcdef") {
		t.Fatalf("revoke: %d %q", code, out)
	}
	want := "POST /v1/apps/hello/tokens,GET /v1/apps/hello/tokens,DELETE /v1/apps/hello/tokens/0123456789abcdef"
	if strings.Join(f.seen, ",") != want || f.auths[0] != "Bearer person-token" {
		t.Fatalf("requests: %v %v", f.seen, f.auths)
	}
	for _, bad := range [][]string{{"tokens"}, {"tokens", "make", "hello"}, {"tokens", "create"}, {"tokens", "revoke", "hello"}, {"tokens", "list", "Bad"}} {
		if code, _, errOut := runCmd(d, bad...); code != 2 || !strings.Contains(errOut, "a token that someone without a limit made is not held by a limit") && bad[len(bad)-1] != "Bad" {
			t.Errorf("%v: %d %s", bad, code, errOut)
		}
	}
}

func TestAPITokenFromEnvironment(t *testing.T) {
	f := newFakeTokenServer(t)
	d := f.deps(map[string]string{"SHIPELLE_API_TOKEN": "shipelledt_0123456789abcdef_SECRET", "SHIPELLE_TOKEN": "person-token"})
	fd := &fakeDocker{}
	d.docker = fd.run
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deploy", "app.toml"), []byte(helloAppTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCmd(d, "auth", "docker", "--dir", dir)
	if code != 0 || !strings.Contains(out, "apps/hello only") || len(fd.calls) != 1 {
		t.Fatalf("auth docker: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runCmd(d, "auth", "docker", "--app", "hello")
	if code != 0 || !strings.Contains(out, "apps/hello only") {
		t.Fatalf("auth docker --app: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := runCmd(d, "auth", "docker", "--dir", t.TempDir()); code != 2 || !strings.Contains(errOut, "--app") {
		t.Fatalf("no app: %d %q", code, errOut)
	}
	if code, _, errOut := runCmd(d, "status", "other"); code == 0 || !strings.Contains(errOut, "may only deploy") {
		t.Fatalf("other app: %d %q", code, errOut)
	}
	for i, a := range f.auths {
		if a != "Bearer shipelledt_0123456789abcdef_SECRET" {
			t.Fatalf("request %d (%s) sent %q, not the deploy token", i, f.seen[i], a)
		}
	}
	if f.seen[0] != "POST /v1/registry/token?app=hello" || f.seen[1] != "POST /v1/registry/token?app=hello" {
		t.Fatalf("requests: %v", f.seen)
	}
}

const helloAppTOML = `version = 1
name = "hello"
image = "shipelle-hello"
port = 8080
health = "/healthz"
cpu = 0.25
memory = "0.5Gi"
access = "public"
secrets = ["greeting"]

[scale]
min = 0
max = 1

[vars]
GREETING_FILE = "/mnt/secrets/greeting"

[env.dev]`
