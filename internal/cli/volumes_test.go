package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

type fakeVolumes struct {
	mu     sync.Mutex
	calls  []string
	bodies []string
	list   string
	status int
	reply  string
	srv    *httptest.Server
}

func newFakeVolumes(t *testing.T) *fakeVolumes {
	f := &fakeVolumes{list: `{"env":"dev","app":"web","volumes":[{"name":"data","sizeGB":1,"share":"web-data","registered":true,"mountedAt":"/data"},{"name":"logs","sizeGB":5,"share":"web-logs","registered":false}]}`}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.bodies = append(f.bodies, string(b))
		status, reply := f.status, f.reply
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer server-token" {
			w.WriteHeader(401)
			return
		}
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(reply))
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/web/volumes":
			_, _ = w.Write([]byte(f.list))
		case "POST /v1/apps/web/volumes":
			var body map[string]any
			_ = json.Unmarshal(b, &body)
			_ = json.NewEncoder(w).Encode(map[string]any{"env": "dev", "app": "web", "volume": body["name"], "sizeGB": body["sizeGB"], "share": "web-" + body["name"].(string)})
		case "DELETE /v1/apps/web":
			_, _ = w.Write([]byte(`{"app":"web","destroyed":true,"state":"done","secretsRemoved":[],"repositoryRemoved":"","tokensRevoked":[],"volumesRemoved":["data","logs"]}`))
		case "DELETE /v1/apps/web/volumes/data":
			_, _ = w.Write([]byte(`{"env":"dev","app":"web","volume":"data","destroyed":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeVolumes) deps(stdin string, terminal bool) deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL}
	return deps{
		stdin:         strings.NewReader(stdin),
		http:          f.srv.Client(),
		getenv:        func(k string) string { return env[k] },
		serverTokens:  func() (auth.TokenSource, error) { return auth.Static("server-token"), nil },
		now:           func() time.Time { return time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC) },
		stdinTerminal: func() bool { return terminal },
	}
}

func (f *fakeVolumes) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

func TestVolumesCreate(t *testing.T) {
	f := newFakeVolumes(t)
	code, out, errOut := runCmd(f.deps("", false), "volumes", "create", "data", "-a", "web", "--size", "3")
	if code != 0 || !strings.Contains(out, "created volume data (3 GB) for app web in env dev") || !strings.Contains(out, "[[mounts]]") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if c := f.seen(); len(c) != 1 || c[0] != "POST /v1/apps/web/volumes" || f.bodies[0] != `{"name":"data","sizeGB":3}` {
		t.Fatalf("calls: %v %v", c, f.bodies)
	}
	if code, out, _ := runCmd(f.deps("", false), "volumes", "create", "logs", "--app", "web", "--json"); code != 0 || !strings.Contains(out, `"sizeGB": 1`) || f.bodies[1] != `{"name":"logs","sizeGB":1}` {
		t.Fatalf("default size: %d %q %v", code, out, f.bodies)
	}
}

func TestVolumesList(t *testing.T) {
	f := newFakeVolumes(t)
	code, out, _ := runCmd(f.deps("", false), "volumes", "list", "-a", "web")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "NAME SIZE MOUNTED AT STATE" || strings.Join(strings.Fields(lines[1]), " ") != "data 1GB /data ready" || strings.Join(strings.Fields(lines[2]), " ") != "logs 5GB - unregistered" {
		t.Fatalf("list: %d %q", code, out)
	}
	code, out, _ = runCmd(f.deps("", false), "volumes", "ls", "-a", "web", "--json")
	var vols []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &vols) != nil || len(vols) != 2 || vols[0]["mountedAt"] != "/data" {
		t.Fatalf("json: %d %q", code, out)
	}
	f.list = `{"env":"dev","app":"web","volumes":[]}`
	if code, out, _ := runCmd(f.deps("", false), "volumes", "list", "-a", "web"); code != 0 || out != "no volumes for app web in env dev\n" {
		t.Fatalf("empty: %d %q", code, out)
	}
}

func TestVolumesDestroyConfirm(t *testing.T) {
	f := newFakeVolumes(t)
	if code, _, errOut := runCmd(f.deps("", false), "volumes", "destroy", "data", "-a", "web"); code != 2 || !strings.Contains(errOut, "--confirm data") {
		t.Fatalf("no terminal: %d %q", code, errOut)
	}
	if code, _, errOut := runCmd(f.deps("", false), "volumes", "destroy", "data", "-a", "web", "--confirm", "web"); code != 2 || !strings.Contains(errOut, "nothing destroyed") {
		t.Fatalf("wrong confirm: %d %q", code, errOut)
	}
	if code, _, errOut := runCmd(f.deps("logs\n", true), "volumes", "destroy", "data", "-a", "web"); code != 2 || !strings.Contains(errOut, "Type the volume's name") || !strings.Contains(errOut, "nothing destroyed") {
		t.Fatalf("wrong typed: %d %q", code, errOut)
	}
	if c := f.seen(); len(c) != 0 {
		t.Fatalf("server called before a confirm: %v", c)
	}
	if code, out, _ := runCmd(f.deps("data\n", true), "volumes", "destroy", "data", "-a", "web"); code != 0 || !strings.Contains(out, "destroyed volume data of app web in env dev") || f.bodies[0] != `{"confirm":"data"}` {
		t.Fatalf("typed: %d %q %v", code, out, f.bodies)
	}
	if code, out, _ := runCmd(f.deps("", false), "volumes", "destroy", "data", "-a", "web", "--confirm", "data", "--json"); code != 0 || !strings.Contains(out, `"destroyed": true`) {
		t.Fatalf("--confirm: %d %q", code, out)
	}
}

func TestDestroyReportsRemovedVolumes(t *testing.T) {
	f := newFakeVolumes(t)
	code, out, _ := runCmd(f.deps("", false), "destroy", "web", "--confirm", "web")
	if code != 0 || !strings.Contains(out, "removed 2 volume(s) of web and their data: data, logs") {
		t.Fatalf("destroy: %d %q", code, out)
	}
}

func TestVolumesServerErrors(t *testing.T) {
	f := newFakeVolumes(t)
	f.status, f.reply = 409, `{"error":"volume data is mounted at /data by app web: remove its [[mounts]] entry from deploy/app.toml and shipelle deploy first"}`
	if code, _, errOut := runCmd(f.deps("", false), "volumes", "destroy", "data", "-a", "web", "--confirm", "data"); code != 1 || !strings.Contains(errOut, "mounted at /data") {
		t.Fatalf("mounted: %d %q", code, errOut)
	}
	f.status, f.reply = 404, `{"error":"volume data of app web not found in env dev"}`
	if code, _, errOut := runCmd(f.deps("", false), "volumes", "destroy", "data", "-a", "web", "--confirm", "data"); code != 1 || !strings.Contains(errOut, "volume data of app web not found") {
		t.Fatalf("missing: %d %q", code, errOut)
	}
	if code, _, errOut := runCmd(f.deps("", false), "volumes", "list", "-a", "web"); code != 1 || !strings.Contains(errOut, "does not serve volumes yet") {
		t.Fatalf("old server: %d %q", code, errOut)
	}
}

func TestVolumesUsage(t *testing.T) {
	f := newFakeVolumes(t)
	for _, args := range [][]string{
		{"volumes"}, {"volumes", "resize", "data", "-a", "web"},
		{"volumes", "create", "data"}, {"volumes", "create", "-a", "web"}, {"volumes", "create", "my-data", "-a", "web"}, {"volumes", "create", "Data", "-a", "web"},
		{"volumes", "create", "data", "-a", "web", "--size", "0"}, {"volumes", "create", "data", "-a", "web", "--size", "101"}, {"volumes", "create", "data", "-a", "Web"},
		{"volumes", "list"}, {"volumes", "list", "extra", "-a", "web"},
		{"volumes", "destroy", "-a", "web"}, {"volumes", "destroy", "data"}, {"volumes", "destroy", "bad-name", "-a", "web", "--confirm", "bad-name"},
	} {
		if code, _, errOut := runCmd(f.deps("", false), args...); code != 2 || !strings.HasPrefix(errOut, "shipelle:") {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if c := f.seen(); len(c) != 0 {
		t.Fatalf("server called: %v", c)
	}
}

func TestVolumesTopic(t *testing.T) {
	text := topicText("volumes")
	for _, want := range []string{"shipelle volumes create <name> -a <app>", "shipelle volumes list -a <app>", "shipelle volumes destroy <name> -a <app>", "--size", "--confirm", "[[mounts]]", "source = \"data\"", "destination = \"/data\"", "shipelle destroy <app>", "/mnt/secrets"} {
		if !strings.Contains(text, want) {
			t.Errorf("shipelle help volumes lacks %q", want)
		}
	}
	if !strings.Contains(topicText("deploy"), "[[mounts]]") {
		t.Error("shipelle help deploy does not name [[mounts]]")
	}
	code, out, _ := runCmd(deps{}, "help")
	if code != 0 || !strings.Contains(out, "volumes") {
		t.Fatalf("shipelle help: %d %q", code, out)
	}
}

func TestDestroySaysThatTheRepositoryIsKept(t *testing.T) {
	f := newFakeVolumes(t)
	f.status, f.reply = 200, `{"app":"web","destroyed":true,"state":"done","secretsRemoved":[],"repositoryRemoved":"","repositoryKept":"exampleregistry.azurecr.io/apps/web","repositoryKeptReason":"something else runs an image of it"}`
	code, out, errOut := runCmd(f.deps("", false), "destroy", "web", "--confirm", "web")
	if code != 0 || !strings.Contains(out, "kept the registry repository exampleregistry.azurecr.io/apps/web, because something else runs an image of it: someone without a limit removes it with shipelle destroy web\n") || strings.Contains(out, "removed the registry") {
		t.Fatalf("destroy: %d %q %q", code, out, errOut)
	}
}
