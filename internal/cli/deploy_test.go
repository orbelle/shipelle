package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/orbelle/shipelle/internal/appconfig"
)

const exampleDir = "../../examples/hello"

type fakeDeploy struct {
	mu       sync.Mutex
	status   int
	errBody  string
	previous string
	serving  string
	rollback int
	rolled   []string
	health   []string
	secrets  []string
	state    string
	polls    int
	requests []string
	bodies   []map[string]string
	srv      *httptest.Server
}

func newFakeDeploy(t *testing.T, health ...string) *fakeDeploy {
	f := &fakeDeploy{health: health, previous: "hello--d0", serving: "hello--dk", state: "Running"}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/env":
			_ = json.NewEncoder(w).Encode(map[string]string{"env": "dev", "registry": "exampleregistry.azurecr.io"})
		case r.Method == "POST" && r.URL.Path == "/v1/apps/hello/deploy":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.bodies = append(f.bodies, b)
			if f.status != 0 {
				w.WriteHeader(f.status)
				_, _ = w.Write([]byte(f.errBody))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "hello", "image": "sharedregistry.azurecr.io/shipelle-hello:" + b["tag"], "revision": "hello--d1", "previous": f.previous, "created": f.previous == "", "secrets": f.secrets, "state": "accepted"})
		case r.Method == "POST" && r.URL.Path == "/v1/apps/hello/rollback":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.rolled = append(f.rolled, b["failed"])
			if f.rollback != 0 {
				w.WriteHeader(f.rollback)
				_, _ = w.Write([]byte(`{"error":"no"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"app": "hello", "failed": b["failed"], "serving": f.serving, "deactivated": true})
		case r.Method == "GET" && r.URL.Path == "/v1/apps/hello":
			i := f.polls
			if i >= len(f.health) {
				i = len(f.health) - 1
			}
			f.polls++
			revs := []map[string]any{}
			if f.health[i] != "" {
				revs = append(revs, map[string]any{"name": "hello--d1", "active": true, "health": f.health[i], "state": f.state})
			}
			if f.previous != "" {
				revs = append(revs, map[string]any{"name": f.previous, "active": true, "health": "Healthy", "state": "Running"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": map[string]any{"name": "hello", "url": "https://hello.dev.example.com", "revisions": revs}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDeploy) deps() deps {
	return (&fakeRelease{srv: f.srv}).deps()
}

func runDeploy(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, append([]string{"deploy"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestExampleHelloConfig(t *testing.T) {
	cfg, err := appconfig.Load(exampleDir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "hello" || cfg.Port != 8080 || cfg.Health != "/healthz" || len(cfg.Secrets) != 1 || cfg.Secrets[0] != "greeting" {
		t.Fatalf("%+v", cfg)
	}
	if p := appconfig.CheckDockerfile(exampleDir, cfg.Port); len(p) != 0 {
		t.Fatalf("Dockerfile: %v", p)
	}
	raw, err := os.ReadFile(filepath.Join(exampleDir, "Dockerfile"))
	if err != nil || !strings.Contains(string(raw), "FROM busybox") {
		t.Fatalf("the sample's final stage has no shell: %v", err)
	}
}

func TestDeploySendsConfigAndTag(t *testing.T) {
	f := newFakeDeploy(t, "Healthy")
	code, out, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0")
	if code != 0 || out != "deployed sharedregistry.azurecr.io/shipelle-hello:v0.1.0 to hello in env dev: revision hello--d1 is healthy at https://hello.dev.example.com\n" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	raw, _ := os.ReadFile(filepath.Join(exampleDir, appconfig.File))
	if len(f.bodies) != 1 || f.bodies[0]["tag"] != "v0.1.0" || f.bodies[0]["config"] != string(raw) {
		t.Fatalf("bodies: %v", f.bodies)
	}
}

func TestDeployNamesTheSecretsThatTheAppWasGiven(t *testing.T) {
	const line = "hello has the secrets: greeting, log-level\n"
	for _, more := range [][]string{nil, {"--no-wait"}} {
		f := newFakeDeploy(t, "Healthy")
		f.secrets = []string{"greeting", "log-level"}
		args := append([]string{"--dir", exampleDir, "--tag", "v0.1.0"}, more...)
		if code, out, errOut := runDeploy(f.deps(), args...); code != 0 || !strings.HasSuffix(out, line) {
			t.Errorf("%v: %d %q %q", more, code, out, errOut)
		}
		code, out, _ := runDeploy(f.deps(), append(args, "--json")...)
		var got struct{ Secrets []string }
		if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || strings.Join(got.Secrets, " ") != "greeting log-level" {
			t.Errorf("%v --json: %d %q", more, code, out)
		}
	}
	d, _, dir := sandboxDeploy(t, workerSandbox, strings.Replace(sandboxDone, `"state"`, `"secrets":["key"],"state"`, 1))
	if code, out, _ := runDeploy(d, "--dir", dir, "--tag", "v1"); code != 0 || !strings.HasSuffix(out, "worker has the secrets: key\n") {
		t.Errorf("sandbox: %d %q", code, out)
	}
	if code, out, _ := runDeploy(d, "--dir", dir, "--tag", "v1", "--json"); code != 0 || !strings.Contains(out, "\"secrets\": [\n    \"key\"\n  ]") {
		t.Errorf("sandbox --json: %d %q", code, out)
	}
}

func TestDeployWaitsForHealthyRevision(t *testing.T) {
	f := newFakeDeploy(t, "", "unknown", "Healthy")
	code, out, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0")
	if code != 0 || !strings.Contains(out, "revision hello--d1 is healthy at https://hello.dev.example.com") || f.polls != 3 {
		t.Fatalf("%d %q %q polls %d", code, out, errOut, f.polls)
	}
}

func TestDeployUnhealthyRevision(t *testing.T) {
	f := newFakeDeploy(t, "Unhealthy")
	f.state = "Failed"
	code, out, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0")
	if code != 1 || out != "" || !strings.Contains(errOut, "revision hello--d1 is not healthy: it is Unhealthy (state Failed); rolled back: revision hello--dk serves all traffic; hello--d1 is deactivated (shipelle logs hello)") || strings.Contains(errOut, "hello--d0") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if strings.Join(f.rolled, ",") != "hello--d1" {
		t.Fatalf("rollback requests: %v", f.rolled)
	}
	f = newFakeDeploy(t, "Unhealthy")
	f.previous, f.rollback = "", 409
	code, out, errOut = runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0", "--json")
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 1 || res["healthy"] != false || res["serving"] != "" || res["rolledBack"] != false || !strings.Contains(errOut, "no earlier revision is healthy, so nothing serves hello") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestDeployTimesOut(t *testing.T) {
	f := newFakeDeploy(t, "unknown")
	code, _, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0", "--timeout", "1m")
	if code != 1 || !strings.Contains(errOut, "it is still unknown (state Running) after 1m0s; rolled back: revision hello--dk serves all traffic; hello--d1 is deactivated") {
		t.Fatalf("%d %q", code, errOut)
	}
}

func TestDeployFailedRollbackJSON(t *testing.T) {
	f := newFakeDeploy(t, "Unhealthy")
	code, out, _ := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0", "--json")
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 1 || res["serving"] != "hello--dk" || res["rolledBack"] != true || res["previous"] != "hello--d0" {
		t.Fatalf("%d %q", code, out)
	}
}

func TestDeployRollbackOlderServer(t *testing.T) {
	f := newFakeDeploy(t, "Unhealthy")
	f.rollback = 404
	code, _, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0")
	if code != 1 || !strings.Contains(errOut, "the shipelle server in env dev cannot roll back yet: it needs a newer shipelle server release; the previous revision hello--d0 may still serve") {
		t.Fatalf("%d %q", code, errOut)
	}
	f = newFakeDeploy(t, "Unhealthy")
	f.rollback = 502
	code, _, errOut = runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0")
	if code != 1 || !strings.Contains(errOut, "the roll back failed (") || !strings.Contains(errOut, "shipelle status hello shows which revision serves") {
		t.Fatalf("%d %q", code, errOut)
	}
}

func TestDeployJSON(t *testing.T) {
	f := newFakeDeploy(t, "Healthy")
	code, out, _ := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0", "--json")
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != 0 {
		t.Fatalf("%d %q %v", code, out, err)
	}
	if res["env"] != "dev" || res["app"] != "hello" || res["revision"] != "hello--d1" || res["previous"] != "hello--d0" || res["healthy"] != true || res["url"] != "https://hello.dev.example.com" || res["image"] != "sharedregistry.azurecr.io/shipelle-hello:v0.1.0" || res["deployed"] != true {
		t.Fatalf("%v", res)
	}
}

func TestDeployNoWait(t *testing.T) {
	f := newFakeDeploy(t, "Healthy")
	code, out, _ := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v0.1.0", "--no-wait")
	if code != 0 || !strings.Contains(out, "as revision hello--d1: not waiting") || f.polls != 0 || len(f.rolled) != 0 {
		t.Fatalf("%d %q polls %d", code, out, f.polls)
	}
}

func TestDeployRefusals(t *testing.T) {
	f := newFakeDeploy(t, "Healthy")
	for _, args := range [][]string{{"--dir", exampleDir}, {"--dir", exampleDir, "--tag", "v1;x"}, {"--dir", exampleDir, "--tag", "v1", "extra"}, {"--dir", exampleDir, "--tag", "v1", "--timeout", "0s"}} {
		if code, _, _ := runDeploy(f.deps(), args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if code, _, errOut := runDeploy(f.deps(), "--dir", t.TempDir(), "--tag", "v1"); code != 1 || !strings.Contains(errOut, "shipelle init") {
		t.Errorf("no app.toml: %d %q", code, errOut)
	}
	if len(f.requests) != 0 {
		t.Fatalf("called the server for a refused deploy: %v", f.requests)
	}
	f.status, f.errBody = 409, `{"error":"refusing to deploy hello: it is the shipelle server itself (shipelle release changes it)"}`
	if code, out, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v1"); code != 1 || out != "" || !strings.Contains(errOut, "it is the shipelle server itself") {
		t.Fatalf("409: %d %q %q", code, out, errOut)
	}
	f.errBody = `{"error":"app hello declares secrets that are not set in env dev","missing":["greeting"]}`
	code, out, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v1", "--json")
	if code != 1 || !strings.Contains(out, `"missing": [`) || !strings.Contains(errOut, "not set in env dev: greeting (shipelle secrets set hello <name>); nothing was deployed") {
		t.Fatalf("missing: %d %q %q", code, out, errOut)
	}
	f.status, f.errBody = 404, `{}`
	if code, _, errOut := runDeploy(f.deps(), "--dir", exampleDir, "--tag", "v1"); code != 1 || !strings.Contains(errOut, "newer shipelle server release") {
		t.Fatalf("404: %d %q", code, errOut)
	}
	if f.polls != 0 {
		t.Fatalf("polled after a refusal: %d", f.polls)
	}
}

func TestDeployReadsConfigFile(t *testing.T) {
	f := newFakeDeploy(t, "Healthy")
	dir := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(exampleDir, "deploy", "app.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "deploy", "hello.toml")
	writeFile(t, cfg, string(raw))
	code, out, errOut := runDeploy(f.deps(), "--config", cfg, "--tag", "v7")
	if code != 0 || !strings.Contains(out, "deployed sharedregistry.azurecr.io/shipelle-hello:v7 to hello") {
		t.Fatalf("deploy --config: %d %q %q", code, out, errOut)
	}
	if len(f.bodies) != 1 || f.bodies[0]["config"] != string(raw) {
		t.Fatalf("the server did not get the --config file: %v", f.bodies)
	}
	if code, _, errOut := runDeploy(f.deps(), "--config", filepath.Join(dir, "deploy", "none.toml"), "--tag", "v7"); code != 1 || !strings.Contains(errOut, "none.toml: run shipelle init --config") {
		t.Fatalf("missing --config file: %d %q", code, errOut)
	}
	if len(f.bodies) != 1 {
		t.Fatalf("deployed without a file: %v", f.bodies)
	}
}

func TestDeployImageMustBeTheConfigFilesApp(t *testing.T) {
	f := newFakeDeploy(t, "Healthy")
	dir := severalAppRepo(t)
	cfg := filepath.Join(dir, "deploy", "web.toml")
	code, _, errOut := runDeploy(f.deps(), "--image", "worker:v1", "--config", cfg)
	if code != 2 || !strings.Contains(errOut, "--image is for app worker, but "+cfg+" names app web") {
		t.Fatalf("--image for another app: %d %q", code, errOut)
	}
	if len(f.requests) != 0 {
		t.Fatalf("called the server: %v", f.requests)
	}
}
