package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/secretname"
)

type fakeServer struct {
	env       map[string]string
	apps      map[string]bool
	actions   []string
	bodies    []string
	mu        sync.Mutex
	secrets   map[string]string
	requests  []string
	tokens    []string
	status    int
	srv       *httptest.Server
	protected map[string]string
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{secrets: map[string]string{"web--existing": "old-value"}, apps: map[string]bool{"web": true}}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		f.tokens = append(f.tokens, r.Header.Get("Authorization"))
		if f.status != 0 {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(`{"error":"caller is not in the developers group"}`))
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if exp := parts[len(parts)-1]; exp == "secrets-export" {
			app := "global"
			if len(parts) == 4 {
				app = parts[2]
			}
			f.actions = append(f.actions, "GET "+app+"/secrets-export")
			list := []map[string]string{}
			names := []string{}
			for k := range f.secrets {
				if n, ok := strings.CutPrefix(k, app+"--"); ok {
					names = append(names, n)
				}
			}
			sortStrings(names)
			for _, n := range names {
				entry := map[string]string{"name": n, "value": f.secrets[app+"--"+n]}
				if env, ok := secretname.EnvName(n); ok {
					entry["env"] = env
				}
				list = append(list, entry)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": app, "secrets": list})
			return
		}
		if len(parts) >= 2 && parts[0] == "v1" && parts[1] == "secrets" {
			if r.Method == http.MethodPost && len(parts) == 3 && parts[2] == "deploy" {
				f.actions = append(f.actions, "POST global/deploy")
				_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "failed": 1, "apps": []map[string]string{{"app": "api", "error": "app api has no containers"}, {"app": "web", "revision": "web--d3"}}})
				return
			}
			parts = append([]string{"v1", "apps", "global", "secrets"}, parts[2:]...)
		}
		if len(parts) >= 3 && parts[0] == "v1" && parts[1] == "apps" && (len(parts) == 3 || parts[3] != "secrets") {
			app := parts[2]
			b, _ := io.ReadAll(r.Body)
			f.actions = append(f.actions, r.Method+" "+strings.Join(parts[2:], "/"))
			f.bodies = append(f.bodies, string(b))
			if !f.apps[app] {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"app not found"}`))
				return
			}
			switch {
			case len(parts) == 3 && r.Method == http.MethodGet:
				by := f.protected[app]
				_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": map[string]any{"name": app, "protected": by != "", "protectedBy": by}})
			case len(parts) == 4 && parts[3] == "restart":
				_ = json.NewEncoder(w).Encode(map[string]any{"app": app, "restarted": []string{app + "--r2"}})
			case len(parts) == 4 && parts[3] == "scale":
				_ = json.NewEncoder(w).Encode(map[string]any{"app": app, "state": "accepted"})
			case len(parts) == 4:
				_ = json.NewEncoder(w).Encode(map[string]any{"app": app, "action": parts[3], "state": "done"})
			case r.Method == http.MethodDelete:
				delete(f.apps, app)
				removed := []string{}
				for k := range f.secrets {
					if n, ok := strings.CutPrefix(k, app+"--"); ok {
						removed = append(removed, n)
						delete(f.secrets, k)
					}
				}
				sortStrings(removed)
				_ = json.NewEncoder(w).Encode(map[string]any{"app": app, "destroyed": true, "secretsRemoved": removed, "repositoryRemoved": "exampleregistry.azurecr.io/apps/" + app})
			}
			return
		}
		if len(parts) < 4 || parts[0] != "v1" || parts[1] != "apps" || parts[3] != "secrets" {
			w.WriteHeader(404)
			return
		}
		app := parts[2]
		switch {
		case r.Method == http.MethodGet && len(parts) == 4:
			names := []string{}
			for k := range f.secrets {
				if n, ok := strings.CutPrefix(k, app+"--"); ok {
					names = append(names, n)
				}
			}
			sortStrings(names)
			list := []map[string]string{}
			for _, n := range names {
				sum := sha256.Sum256([]byte(f.secrets[app+"--"+n]))
				entry := map[string]string{"name": n, "digest": hex.EncodeToString(sum[:])[:12]}
				if env, ok := secretname.EnvName(n); ok {
					entry["env"] = env
				}
				list = append(list, entry)
			}
			if app != "global" {
				for k, v := range f.secrets {
					n, ok := strings.CutPrefix(k, "global--")
					if _, own := f.secrets[app+"--"+n]; !ok || own {
						continue
					}
					sum := sha256.Sum256([]byte(v))
					entry := map[string]string{"name": n, "digest": hex.EncodeToString(sum[:])[:12], "source": "global"}
					if env, ok := secretname.EnvName(n); ok {
						entry["env"] = env
					}
					list = append(list, entry)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": app, "names": names, "secrets": list})
		case r.Method == http.MethodPost && len(parts) == 5 && parts[4] == "deploy":
			f.actions = append(f.actions, "POST "+app+"/secrets/deploy")
			if !f.apps[app] {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"app not found"}`))
				return
			}
			vars := []string{}
			for k := range f.secrets {
				if n, ok := strings.CutPrefix(k, app+"--"); ok {
					if env, ok := secretname.EnvName(n); ok {
						vars = append(vars, env)
					}
				}
			}
			sortStrings(vars)
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": app, "names": []string{"1x", "existing"}, "secrets": []string{"existing"}, "vars": vars, "revision": app + "--d2", "state": "accepted"})
		case r.Method == http.MethodGet && len(parts) == 5:
			v, ok := f.secrets[app+"--"+parts[4]]
			if !ok {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"no secret"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"app": app, "name": parts[4], "value": v})
		case r.Method == http.MethodPost && len(parts) == 5 && parts[4] == "sync":
			var b struct {
				Names []string `json:"names"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.bodies = append(f.bodies, strings.Join(b.Names, ","))
			if !f.apps[app] {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"app not found"}`))
				return
			}
			missing := []string{}
			for _, n := range b.Names {
				if _, ok := f.secrets[app+"--"+n]; !ok {
					missing = append(missing, n)
				}
			}
			if len(missing) > 0 {
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "not set", "missing": missing})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": app, "names": b.Names, "mount": "/mnt/secrets", "newRevision": true, "restarted": []string{}, "state": "accepted"})
		case r.Method == http.MethodPut && len(parts) == 5:
			var b struct {
				Value string `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.secrets[app+"--"+parts[4]] = b.Value
			w.WriteHeader(204)
		case r.Method == http.MethodDelete && len(parts) == 5:
			if _, ok := f.secrets[app+"--"+parts[4]]; !ok {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":"no secret"}`))
				return
			}
			delete(f.secrets, app+"--"+parts[4])
			w.WriteHeader(204)
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func (f *fakeServer) deps(stdin string) deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL + "/"}
	for k, v := range f.env {
		env[k] = v
	}
	return deps{
		stdin:  strings.NewReader(stdin),
		http:   f.srv.Client(),
		getenv: func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) {
			return auth.Static("server-token"), nil
		},
	}
}

func runSecrets(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, append([]string{"secrets"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestSecretsList(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--db-password"] = "s3cret"
	f.secrets["api--other"] = "x"
	code, out, errOut := runSecrets(f.deps(""), "list", "web")
	if code != 0 || !strings.HasPrefix(out, "DB_PASSWORD") || !strings.Contains(out, "sha256:") || strings.Count(out, "\n") != 2 || !strings.Contains(out, "\nEXISTING ") {
		t.Fatalf("list: %d %q %q", code, out, errOut)
	}
	if strings.Contains(out, "s3cret") || strings.Contains(out, "old-value") {
		t.Fatal("value printed")
	}
	if f.tokens[0] != "Bearer server-token" {
		t.Fatalf("token %q", f.tokens[0])
	}
}

func TestSecretsListJSON(t *testing.T) {
	f := newFakeServer(t)
	code, out, _ := runSecrets(f.deps(""), "list", "web", "--json")
	var v struct {
		Env   string   `json:"env"`
		App   string   `json:"app"`
		Names []string `json:"names"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.App != "web" || len(v.Names) != 1 || v.Names[0] != "existing" {
		t.Fatalf("json: %d %q", code, out)
	}
	code, out, _ = runSecrets(f.deps(""), "list", "empty-app")
	if code != 0 || !strings.Contains(out, "no secrets for empty-app") {
		t.Fatalf("empty: %d %q", code, out)
	}
}

func TestSecretsSetFromStdin(t *testing.T) {
	f := newFakeServer(t)
	code, out, errOut := runSecrets(f.deps("p@ss=word\n"), "set", "web", "db-password")
	if code != 0 {
		t.Fatalf("set: %d %s", code, errOut)
	}
	if f.secrets["web--db-password"] != "p@ss=word" {
		t.Fatalf("stored %q", f.secrets["web--db-password"])
	}
	if strings.Contains(out+errOut, "p@ss") {
		t.Fatal("value echoed")
	}
	if !strings.Contains(out, "set db-password") || !strings.Contains(out, "web rolls out revision web--d2") {
		t.Fatalf("output %q", out)
	}
	if code, _, _ := runSecrets(f.deps("again"), "set", "web", "db-password"); code != 0 || f.secrets["web--db-password"] != "again" {
		t.Fatal("set is not idempotent")
	}
}

func TestSecretsSetRefusesTerminalAndEmpty(t *testing.T) {
	f := newFakeServer(t)
	if code, _, errOut := runSecrets(f.deps(""), "set", "web", "x"); code != 2 || !strings.Contains(errOut, "empty value") {
		t.Fatalf("empty: %d %q", code, errOut)
	}
	tty, err := os.Open("/dev/tty")
	if err == nil {
		defer tty.Close()
		d := f.deps("")
		d.stdin = tty
		if code, _, errOut := runSecrets(d, "set", "web", "x"); code != 2 || !strings.Contains(errOut, "stdin") {
			t.Fatalf("terminal: %d %q", code, errOut)
		}
	}
	if len(f.requests) != 0 {
		t.Fatalf("requests made: %v", f.requests)
	}
}

func TestSecretsNoValueArgument(t *testing.T) {
	f := newFakeServer(t)
	for _, args := range [][]string{{"set", "web", "x", "value-on-argv"}, {"set", "web", "x=value"}, {"import", "web", "x=value"}, {"list"}, {"bogus", "web"}} {
		code, _, errOut := runSecrets(f.deps("v"), args...)
		if code != 2 {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
		if strings.Contains(errOut, "value-on-argv") {
			t.Fatal("argv value echoed")
		}
	}
	if len(f.requests) != 0 {
		t.Fatalf("requests made: %v", f.requests)
	}
}

func TestSecretsImport(t *testing.T) {
	f := newFakeServer(t)
	in := "# app secrets\n\ndb-password=a=b=c\napi-key = k1\r\n"
	code, out, errOut := runSecrets(f.deps(in), "import", "web")
	if code != 0 {
		t.Fatalf("import: %d %s", code, errOut)
	}
	if f.secrets["web--db-password"] != "a=b=c" || f.secrets["web--api-key"] != " k1" {
		t.Fatalf("stored %v", f.secrets)
	}
	if !strings.Contains(out, "set db-password") || !strings.Contains(out, "set api-key") || strings.Contains(out, "a=b=c") {
		t.Fatalf("output %q", out)
	}
	before := len(f.requests)
	if code, _, errOut := runSecrets(f.deps("good=1\nbad_name=2\n"), "import", "web"); code != 2 || !strings.Contains(errOut, "line 2") {
		t.Fatalf("bad name: %d %q", code, errOut)
	}
	if code, _, _ := runSecrets(f.deps("# only\n"), "import", "web"); code != 2 {
		t.Fatal("empty import accepted")
	}
	if len(f.requests) != before {
		t.Fatal("wrote before every name was checked")
	}
}

func TestSecretsUnset(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--a"] = "1"
	f.secrets["web--b"] = "2"
	code, out, _ := runSecrets(f.deps(""), "unset", "web", "a", "b")
	if code != 0 || !strings.Contains(out, "unset a") || !strings.Contains(out, "unset b") || !strings.Contains(out, "rolls out revision web--d2") {
		t.Fatalf("unset: %d %q", code, out)
	}
	code, out, errOut := runSecrets(f.deps(""), "unset", "web", "existing", "gone")
	if code != 1 || !strings.Contains(out, "unset existing") || !strings.Contains(errOut, "gone") {
		t.Fatalf("partial: %d %q %q", code, out, errOut)
	}
}

func TestSecretsJSON(t *testing.T) {
	f := newFakeServer(t)
	code, out, _ := runSecrets(f.deps("v"), "set", "web", "x", "--json")
	var set struct {
		Set     []string `json:"set"`
		Restart string   `json:"restart"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &set) != nil || len(set.Set) != 1 || set.Restart != "done" {
		t.Fatalf("set json: %d %q", code, out)
	}
	code, out, _ = runSecrets(f.deps(""), "unset", "web", "x", "nope", "--json")
	var unset struct {
		Unset   []string `json:"unset"`
		Missing []string `json:"missing"`
	}
	if code != 1 || json.Unmarshal([]byte(out), &unset) != nil || len(unset.Unset) != 1 || len(unset.Missing) != 1 {
		t.Fatalf("unset json: %d %q", code, out)
	}
}

func TestSecretsServerErrors(t *testing.T) {
	f := newFakeServer(t)
	f.status = 403
	if code, _, errOut := runSecrets(f.deps(""), "list", "web"); code != 1 || !strings.Contains(errOut, "developers group") {
		t.Fatalf("403: %d %q", code, errOut)
	}
	f.status = 401
	if code, _, errOut := runSecrets(f.deps(""), "list", "web"); code != 1 || !strings.Contains(errOut, "shipelle login") {
		t.Fatalf("401: %d %q", code, errOut)
	}
}

type recordURL struct {
	mu   sync.Mutex
	urls []string
}

func (r *recordURL) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.urls = append(r.urls, req.URL.String())
	r.mu.Unlock()
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"env":"dev","app":"web","names":["db-password"]}`)), Request: req}, nil
}

func TestSecretsUseConfiguredServer(t *testing.T) {
	rec := &recordURL{}
	calls := 0
	cfg := t.TempDir()
	d := deps{
		getenv:    func(string) string { return "" },
		stdin:     strings.NewReader(""),
		http:      &http.Client{Transport: rec},
		configDir: func() (string, error) { return cfg, nil },
		serverTokens: func() (auth.TokenSource, error) {
			calls++
			return auth.Static("server-token"), nil
		},
	}
	code, _, errOut := runSecrets(d, "list", "web")
	if code != 1 || !strings.Contains(errOut, "install.sh --from") || !strings.Contains(errOut, filepath.Join(cfg, "shipelle", "config.json")) || len(rec.urls) != 0 {
		t.Fatalf("no server configured: %d %q %v", code, errOut, rec.urls)
	}
	if err := os.MkdirAll(filepath.Join(cfg, "shipelle"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"not json", `{"environments":{"dev":{"server":""}}}`, `{"environments":{"dev":{"server":"ftp://x"}}}`, `{"environments":{"dev":{"server":"https://a\"b"}}}`} {
		if err := os.WriteFile(filepath.Join(cfg, "shipelle", "config.json"), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := runSecrets(d, "list", "web"); code != 1 || !strings.Contains(errOut, "holds no http(s) server URL") || len(rec.urls) != 0 {
			t.Fatalf("%s: %d %q", bad, code, errOut)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg, "shipelle", "config.json"), []byte(`{"default": "dev", "environments": {"dev": {"server": "https://shipelle.example.com/"}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runSecrets(d, "list", "web")
	if code != 0 || !strings.Contains(out, "db-password") {
		t.Fatalf("list from the config file: %d %q %q", code, out, errOut)
	}
	if len(rec.urls) != 2 || rec.urls[0] != "https://shipelle.example.com/healthz" || rec.urls[1] != "https://shipelle.example.com/v1/apps/web/secrets" {
		t.Fatalf("request went to %v", rec.urls)
	}
	if calls != 1 {
		t.Fatalf("token source asked %d times", calls)
	}
	d.getenv = func(k string) string {
		return map[string]string{"SHIPELLE_SERVER_URL": "https://override.example.test/"}[k]
	}
	if code, _, errOut := runSecrets(d, "list", "web"); code != 0 || rec.urls[len(rec.urls)-1] != "https://override.example.test/v1/apps/web/secrets" {
		t.Fatalf("SHIPELLE_SERVER_URL over the config file: %d %q %v", code, errOut, rec.urls)
	}
	if code, _, errOut := runSecrets(d, "list", "web", "--env", "prd"); code != 1 || !strings.Contains(errOut, `says it is environment "dev", not "prd"`) {
		t.Fatalf("prd: %d %q", code, errOut)
	}
}

const getDigest = "bf496b76b91b"

func TestSecretsGetMasked(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--db-password"] = "s3cret-value"
	code, out, errOut := runSecrets(f.deps(""), "get", "web", "db-password")
	if code != 0 || !strings.HasPrefix(out, "masked (12 bytes, sha256:"+getDigest+")") || !strings.Contains(out, "--reveal") {
		t.Fatalf("masked: %d %q %q", code, out, errOut)
	}
	if strings.Contains(out+errOut, "s3cret-value") {
		t.Fatal("value shown to a non-terminal")
	}
	if code, _, errOut := runSecrets(f.deps(""), "get", "web", "nope"); code != 1 || !strings.Contains(errOut, "no secret nope") {
		t.Fatalf("missing: %d %q", code, errOut)
	}
}

func TestSecretsGetReveal(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--db-password"] = "s3cret-value"
	code, out, errOut := runSecrets(f.deps(""), "get", "web", "db-password", "--reveal")
	if code != 0 || out != "s3cret-value\n" || strings.Contains(errOut, "s3cret") {
		t.Fatalf("reveal: %d %q %q", code, out, errOut)
	}
}

func TestSecretsGetTerminal(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--db-password"] = "s3cret-value"
	d := f.deps("")
	d.isTerminal = func(io.Writer) bool { return true }
	if code, out, _ := runSecrets(d, "get", "web", "db-password"); code != 0 || out != "s3cret-value\n" {
		t.Fatalf("terminal: %d %q", code, out)
	}
}

func TestSecretsGetNoReveal(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--db-password"] = "s3cret-value"
	f.env = map[string]string{"SHIPELLE_NO_REVEAL": "1"}
	d := f.deps("")
	d.isTerminal = func(io.Writer) bool { return true }
	code, out, errOut := runSecrets(d, "get", "web", "db-password", "--reveal")
	if code != 0 || !strings.HasPrefix(out, "masked") || !strings.Contains(errOut, "SHIPELLE_NO_REVEAL") || strings.Contains(out+errOut, "s3cret-value") {
		t.Fatalf("locked: %d %q %q", code, out, errOut)
	}
	code, out, _ = runSecrets(d, "get", "web", "db-password", "--json", "--reveal")
	if code != 0 || strings.Contains(out, "s3cret-value") || !strings.Contains(out, `"masked": true`) {
		t.Fatalf("locked json: %d %q", code, out)
	}
}

func TestSecretsGetJSON(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--db-password"] = "s3cret-value"
	code, out, _ := runSecrets(f.deps(""), "get", "web", "db-password", "--json")
	var m struct {
		Masked bool   `json:"masked"`
		Length int    `json:"length"`
		SHA256 string `json:"sha256"`
		Value  string `json:"value"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &m) != nil || !m.Masked || m.Length != 12 || len(m.SHA256) != 12 || m.Value != "" {
		t.Fatalf("masked json: %d %q", code, out)
	}
	code, out, _ = runSecrets(f.deps(""), "get", "web", "db-password", "--json", "--reveal")
	if code != 0 || json.Unmarshal([]byte(out), &m) != nil || m.Value != "s3cret-value" {
		t.Fatalf("revealed json: %d %q", code, out)
	}
}

func TestSecretsRestart(t *testing.T) {
	f := newFakeServer(t)
	if code, out, _ := runSecrets(f.deps("v"), "set", "web", "x", "--stage"); code != 0 || !strings.Contains(out, "staged") {
		t.Fatalf("stage: %d %q", code, out)
	}
	if len(f.actions) != 0 {
		t.Fatalf("--stage restarted: %v", f.actions)
	}
	if code, _, _ := runSecrets(f.deps("v"), "set", "web", "x"); code != 0 || len(f.actions) != 2 || f.actions[0] != "GET web" || f.actions[1] != "POST web/secrets/deploy" {
		t.Fatalf("restart: %d %v", code, f.actions)
	}
	code, out, _ := runSecrets(f.deps("v"), "set", "new-app", "x", "--json")
	if code != 0 || !strings.Contains(out, `"restart": "not-deployed"`) {
		t.Fatalf("not deployed: %d %q", code, out)
	}
	code, out, _ = runSecrets(f.deps("a=1\n"), "import", "new-app")
	if code != 0 || !strings.Contains(out, "ready for its first deploy") {
		t.Fatalf("import not deployed: %d %q", code, out)
	}
	if code, out, _ := runSecrets(f.deps(""), "unset", "web", "existing", "--stage", "--json"); code != 0 || !strings.Contains(out, `"restart": "staged"`) {
		t.Fatalf("unset stage: %d %q", code, out)
	}
}

func runCmd(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestScale(t *testing.T) {
	f := newFakeServer(t)
	code, out, errOut := runCmd(f.deps(""), "scale", "web", "--min", "0", "--max", "3")
	if code != 0 || !strings.Contains(out, "scaled to 0-3: web (accepted") || f.bodies[0] != `{"max":3,"min":0}` {
		t.Fatalf("scale: %d %q %q %v", code, out, errOut, f.bodies)
	}
	if code, out, _ := runCmd(f.deps(""), "scale", "web", "--min", "1", "--max", "2", "--json"); code != 0 || !strings.Contains(out, `"env": "dev"`) {
		t.Fatalf("scale json: %d %q", code, out)
	}
	for _, args := range [][]string{{"scale", "web"}, {"scale", "web", "--min", "2", "--max", "1"}, {"scale", "web", "--max", "0"}, {"scale", "Bad", "--min", "0", "--max", "1"}} {
		if code, _, _ := runCmd(f.deps(""), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if code, _, errOut := runCmd(f.deps(""), "scale", "ghost", "--min", "0", "--max", "1"); code != 1 || !strings.Contains(errOut, "not found") {
		t.Fatalf("missing app: %d %q", code, errOut)
	}
}

func TestRestartStopStart(t *testing.T) {
	f := newFakeServer(t)
	for _, c := range [][2]string{{"restart", "restarted web"}, {"stop", "stopped web"}, {"start", "started web"}} {
		code, out, _ := runCmd(f.deps(""), c[0], "web")
		if code != 0 || !strings.Contains(out, c[1]) || f.actions[len(f.actions)-1] != "POST web/"+c[0] {
			t.Fatalf("%s: %d %q %v", c[0], code, out, f.actions)
		}
	}
	if code, _, _ := runCmd(f.deps(""), "restart"); code != 2 {
		t.Fatal("restart without app")
	}
}

func TestDestroyConfirm(t *testing.T) {
	f := newFakeServer(t)
	d := f.deps("")
	d.stdinTerminal = func() bool { return false }
	if code, _, errOut := runCmd(d, "destroy", "web"); code != 2 || !strings.Contains(errOut, "--confirm web") {
		t.Fatalf("no confirm: %d %q", code, errOut)
	}
	if code, _, _ := runCmd(d, "destroy", "web", "--confirm", "other"); code != 2 {
		t.Fatal("wrong confirm")
	}
	if len(f.actions) != 0 {
		t.Fatalf("server called: %v", f.actions)
	}
	prompt := f.deps("nope\n")
	prompt.stdinTerminal = func() bool { return true }
	if code, _, errOut := runCmd(prompt, "destroy", "web"); code != 2 || !strings.Contains(errOut, "Type the app's name") {
		t.Fatalf("wrong typed name: %d %q", code, errOut)
	}
	typed := f.deps("web\n")
	typed.stdinTerminal = func() bool { return true }
	if code, out, _ := runCmd(typed, "destroy", "web"); code != 0 || !strings.Contains(out, "destroyed web") || f.bodies[len(f.bodies)-1] != `{"confirm":"web"}` {
		t.Fatalf("typed: %d %q %v", code, out, f.bodies)
	}
	f.apps["web"] = true
	if code, out, _ := runCmd(d, "destroy", "web", "--confirm", "web", "--json"); code != 0 || !strings.Contains(out, `"destroyed": true`) {
		t.Fatalf("--confirm: %d %q", code, out)
	}
}

func TestDestroyReportsRemovedSecrets(t *testing.T) {
	f := newFakeServer(t)
	f.secrets = map[string]string{"web--db-url": "a", "web--api-key": "b", "global--shared": "c"}
	code, out, _ := runCmd(f.deps(""), "destroy", "web", "--confirm", "web")
	if code != 0 || !strings.Contains(out, "destroyed web") || !strings.Contains(out, "removed 2 secret(s) of web: api-key, db-url") || !strings.Contains(out, "removed the registry repository exampleregistry.azurecr.io/apps/web") {
		t.Fatalf("destroy: %d %q", code, out)
	}
	if _, ok := f.secrets["global--shared"]; !ok || len(f.secrets) != 1 {
		t.Fatalf("secrets after destroy: %v", f.secrets)
	}
	f.apps["web"] = true
	if code, out, _ := runCmd(f.deps(""), "destroy", "web", "--confirm", "web"); code != 0 || strings.Contains(out, "secret(s)") {
		t.Fatalf("destroy with no secrets: %d %q", code, out)
	}
}

func TestSecretsSetEnvNameRollsRevision(t *testing.T) {
	f := newFakeServer(t)
	code, out, errOut := runSecrets(f.deps("postgres://u:pw@db/app\n"), "set", "web", "DATABASE_URL")
	if code != 0 || f.secrets["web--database-url"] != "postgres://u:pw@db/app" {
		t.Fatalf("set: %d %q %q %v", code, out, errOut, f.secrets)
	}
	if got := strings.Join(f.requests, ","); got != "GET /v1/apps/web,PUT /v1/apps/web/secrets/database-url,POST /v1/apps/web/secrets/deploy" {
		t.Fatalf("requests: %s", got)
	}
	if !strings.Contains(out, "set DATABASE_URL") || !strings.Contains(out, "web rolls out revision web--d2") || strings.Contains(out+errOut, "pw@db") {
		t.Fatalf("output: %q %q", out, errOut)
	}
	for _, bad := range []string{"database_url", "DATABASE__URL", "Database_Url"} {
		if code, _, errOut := runSecrets(f.deps("v"), "set", "web", bad); code != 2 || !strings.Contains(errOut, "environment variable name") {
			t.Errorf("%s: %d %q", bad, code, errOut)
		}
	}
}

func TestSecretsImportEnvLines(t *testing.T) {
	f := newFakeServer(t)
	code, out, errOut := runSecrets(f.deps("DATABASE_URL=postgres://x\nAPI_KEY=k=1\n"), "import", "web", "--json")
	if code != 0 || f.secrets["web--database-url"] != "postgres://x" || f.secrets["web--api-key"] != "k=1" {
		t.Fatalf("import: %d %q %q", code, out, errOut)
	}
	if len(f.actions) != 2 || f.actions[0] != "GET web" || f.actions[1] != "POST web/secrets/deploy" {
		t.Fatalf("one deploy after every set: %v", f.actions)
	}
	if !strings.Contains(out, `"revision": "web--d2"`) || !strings.Contains(out, `"restart": "done"`) || strings.Contains(out, "postgres://x") {
		t.Fatalf("output: %q", out)
	}
}

func TestSecretsUnsetRolls(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--database-url"] = "postgres://x"
	code, out, _ := runSecrets(f.deps(""), "unset", "web", "DATABASE_URL")
	if _, still := f.secrets["web--database-url"]; code != 0 || still || !strings.Contains(out, "unset DATABASE_URL") || len(f.actions) != 2 || f.actions[1] != "POST web/secrets/deploy" {
		t.Fatalf("unset: %d %q %v", code, out, f.actions)
	}
}

func TestSecretsStageSkipsDeploy(t *testing.T) {
	f := newFakeServer(t)
	for _, args := range [][]string{{"set", "web", "DATABASE_URL", "--stage"}, {"import", "web", "--stage"}, {"unset", "web", "existing", "--stage"}} {
		code, out, _ := runSecrets(f.deps("DATABASE_URL=v"), args...)
		if code != 0 || !strings.Contains(out, "staged: shipelle secrets deploy web rolls it out as a new revision") {
			t.Fatalf("%v: %d %q", args, code, out)
		}
	}
	if len(f.actions) != 0 {
		t.Fatalf("--stage deployed: %v", f.actions)
	}
}

func TestSecretsDeployCommand(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--database-url"] = "postgres://x"
	code, out, _ := runSecrets(f.deps(""), "deploy", "web")
	if code != 0 || !strings.Contains(out, "web rolls out revision web--d2 with its secrets as environment variables: DATABASE_URL, EXISTING") || strings.Contains(out, "postgres://x") || strings.Contains(out, "old-value") {
		t.Fatalf("deploy: %d %q", code, out)
	}
	code, out, _ = runSecrets(f.deps(""), "deploy", "web", "--json")
	if code != 0 || !strings.Contains(out, `"revision": "web--d2"`) {
		t.Fatalf("deploy json: %d %q", code, out)
	}
	if code, out, _ := runSecrets(f.deps(""), "deploy", "new-app"); code != 1 || !strings.Contains(out, "not deployed yet") {
		t.Fatalf("not deployed: %d %q", code, out)
	}
	if code, _, _ := runSecrets(f.deps(""), "deploy"); code != 2 {
		t.Fatal("deploy without app")
	}
}

func TestSecretsListShowsEnvNamesAndDigests(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--database-url"] = "postgres://x"
	code, out, _ := runSecrets(f.deps(""), "list", "web")
	sum := sha256.Sum256([]byte("postgres://x"))
	if code != 0 || !strings.Contains(out, "DATABASE_URL") || !strings.Contains(out, "sha256:"+hex.EncodeToString(sum[:])[:12]) || strings.Contains(out, "postgres://x") || strings.Contains(out, "old-value") {
		t.Fatalf("list: %d %q", code, out)
	}
	code, out, _ = runSecrets(f.deps(""), "list", "web", "--json")
	if code != 0 || !strings.Contains(out, `"env": "DATABASE_URL"`) || !strings.Contains(out, `"digest"`) || strings.Contains(out, "postgres://x") {
		t.Fatalf("list json: %d %q", code, out)
	}
}

func TestSecretsGlobal(t *testing.T) {
	f := newFakeServer(t)
	code, out, errOut := runSecrets(f.deps("info\n"), "set", "--global", "LOG_LEVEL")
	if code != 0 || f.secrets["global--log-level"] != "info" {
		t.Fatalf("set --global: %d %q %q %v", code, out, errOut, f.secrets)
	}
	if got := strings.Join(f.requests, ","); got != "PUT /v1/secrets/log-level" {
		t.Fatalf("set --global rolled or went elsewhere: %s", got)
	}
	if !strings.Contains(out, "set LOG_LEVEL") || !strings.Contains(out, "shipelle secrets sync --global") {
		t.Fatalf("output: %q", out)
	}
	f.secrets["web--existing"] = "old-value"
	f.secrets["global--existing"] = "hidden"
	code, out, _ = runSecrets(f.deps(""), "list", "web")
	if code != 0 || !strings.Contains(out, "LOG_LEVEL") || !strings.Contains(out, "(global)") {
		t.Fatalf("list web: %d %q", code, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "EXISTING") && strings.Contains(line, "(global)") {
			t.Fatalf("the app's own secret shows as global: %q", out)
		}
	}
	code, out, _ = runSecrets(f.deps(""), "list", "--global")
	if code != 0 || !strings.Contains(out, "LOG_LEVEL") || strings.Contains(out, "(global)") {
		t.Fatalf("list --global: %d %q", code, out)
	}
	f.requests = nil
	code, out, errOut = runSecrets(f.deps(""), "unset", "--global", "LOG_LEVEL")
	if code != 0 || f.secrets["global--log-level"] != "" || strings.Join(f.requests, ",") != "DELETE /v1/secrets/log-level" {
		t.Fatalf("unset --global: %d %q %q %v", code, out, errOut, f.requests)
	}
	if code, _, errOut := runSecrets(f.deps(""), "list", "global"); code != 2 || !strings.Contains(errOut, "reserved") {
		t.Fatalf("app global: %d %q", code, errOut)
	}
}

func TestSecretsSyncGlobal(t *testing.T) {
	f := newFakeServer(t)
	code, out, errOut := runSecrets(f.deps(""), "sync", "--global")
	if code != 1 || !strings.Contains(out, "web rolls out revision web--d3") || !strings.Contains(errOut, "api: app api has no containers") {
		t.Fatalf("sync --global: %d %q %q", code, out, errOut)
	}
	if got := strings.Join(f.requests, ","); got != "POST /v1/secrets/deploy" {
		t.Fatalf("requests: %s", got)
	}
	if code, _, _ := runSecrets(f.deps(""), "sync", "--global", "web"); code != 2 {
		t.Fatalf("sync --global with an app: %d", code)
	}
}

func TestSecretsChangeRefusedOnProtectedApp(t *testing.T) {
	f := newFakeServer(t)
	f.protected = map[string]string{"web": "the shipelle server itself"}
	for _, args := range [][]string{{"set", "web", "x"}, {"unset", "web", "existing"}} {
		in := ""
		if args[0] == "set" {
			in = "v"
		}
		code, _, errOut := runSecrets(f.deps(in), args...)
		if code != 1 || !strings.Contains(errOut, "refusing to "+args[0]+" secrets of web: it is protected (the shipelle server itself)") || !strings.Contains(errOut, "--stage") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	if code, _, errOut := runSecrets(f.deps("A=1\n"), "import", "web"); code != 1 || !strings.Contains(errOut, "it is protected") {
		t.Fatalf("import: %d %q", code, errOut)
	}
	if f.secrets["web--x"] != "" || f.secrets["web--existing"] != "old-value" || f.secrets["web--a"] != "" {
		t.Fatalf("a refused change was stored: %v", f.secrets)
	}
	for _, a := range f.actions {
		if a != "GET web" {
			t.Fatalf("a refused change went past the status read: %v", f.actions)
		}
	}
	if code, out, errOut := runSecrets(f.deps("v"), "set", "web", "x", "--stage"); code != 0 || f.secrets["web--x"] != "v" || !strings.Contains(out, "staged") {
		t.Fatalf("staged set: %d %q %q", code, out, errOut)
	}
}
