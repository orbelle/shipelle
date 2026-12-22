package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type recorded struct {
	Default      string
	Environments map[string]struct{ Server string }
}

func buildCLI(t *testing.T) (file string, binary []byte) {
	t.Helper()
	needCurl(t)
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("installs a real linux build")
	}
	out := filepath.Join(t.TempDir(), "shipelle")
	cmd := exec.Command("go", "build", "-o", out, "../../cmd/shipelle")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return "shipelle-linux-" + runtime.GOARCH, b
}

func namedServer(t *testing.T, name, file string, binary []byte) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(binary)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("the installer sent %s a token", name)
		}
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "env": name})
		case "/download/":
			_, _ = w.Write([]byte(`{"version":"dev","files":[]}`))
		case "/download/SHA256SUMS":
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  " + file + "\n"))
		case "/download/" + file:
			_, _ = w.Write(binary)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func arch() string {
	return map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
}

func install(t *testing.T, home, from string) result {
	t.Helper()
	return run(t, "Linux", arch(), []string{"HOME=" + home, "XDG_CONFIG_HOME=", "SHIPELLE_SERVER_URL="}, "--dir", filepath.Join(home, "bin"), "--from", from)
}

func readRecorded(t *testing.T, path string) (recorded, string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c recorded
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c, string(b)
}

func oneForm(raw string) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal([]byte(raw), &fields) == nil && len(fields) == 2 && fields["default"] != nil && fields["environments"] != nil
}

func TestInstallAddsEachServerAsAnEnvironment(t *testing.T) {
	file, binary := buildCLI(t)
	alpha, beta := namedServer(t, "alpha", file, binary), namedServer(t, "beta", file, binary)
	home := t.TempDir()
	config := filepath.Join(home, ".config", "shipelle", "config.json")

	r := install(t, home, alpha.URL)
	if r.code != 0 || !strings.Contains(r.out, "added environment alpha ("+alpha.URL+"), the default") {
		t.Fatalf("clean machine: %d %q", r.code, r.out)
	}
	if c, raw := readRecorded(t, config); c.Default != "alpha" || c.Environments["alpha"].Server != alpha.URL || len(c.Environments) != 1 || !oneForm(raw) {
		t.Fatalf("clean machine recorded %s", raw)
	}
	for range 2 {
		if r := install(t, home, beta.URL); r.code != 0 {
			t.Fatalf("second server: %d %q", r.code, r.out)
		}
		if c, raw := readRecorded(t, config); c.Default != "alpha" || c.Environments["alpha"].Server != alpha.URL || c.Environments["beta"].Server != beta.URL || len(c.Environments) != 2 {
			t.Fatalf("second server recorded %s", raw)
		}
	}
}

func TestInstallKeepsTheCLIWhenTheServerCannotBeRecorded(t *testing.T) {
	file, binary := buildCLI(t)
	alpha := namedServer(t, "alpha", file, binary)
	silent := namedServer(t, "", file, binary)
	other := namedServer(t, "alpha", file, binary)
	home := t.TempDir()
	config := filepath.Join(home, ".config", "shipelle", "config.json")
	refused := func(server, want string) {
		t.Helper()
		r := install(t, home, server)
		if r.code != 1 || !strings.Contains(r.out, want) || !strings.Contains(r.out, "shipelle is installed, but "+server+" is not recorded") || !strings.Contains(r.out, "env add "+server) {
			t.Fatalf("%s: %d %q", server, r.code, r.out)
		}
		if out, err := exec.Command(filepath.Join(home, "bin", "shipelle"), "--version").Output(); err != nil || !strings.HasPrefix(string(out), "shipelle ") {
			t.Fatalf("shipelle is not installed: %q %v", out, err)
		}
	}
	refused(silent.URL, "names no environment")
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Fatalf("a config file was written: %v", err)
	}
	if r := install(t, home, alpha.URL); r.code != 0 {
		t.Fatalf("alpha: %d %q", r.code, r.out)
	}
	_, before := readRecorded(t, config)
	refused(silent.URL, "names no environment")
	refused(other.URL, "environment alpha is already recorded at "+alpha.URL)
	if _, after := readRecorded(t, config); after != before {
		t.Fatalf("config changed: %s", after)
	}
}

func TestInstallWritesWhereTheCLIReads(t *testing.T) {
	file, binary := buildCLI(t)
	alpha := namedServer(t, "alpha", file, binary)
	xdg := t.TempDir()
	if r := run(t, "Linux", arch(), []string{"XDG_CONFIG_HOME=" + xdg}, "--from", alpha.URL); r.code != 0 {
		t.Fatalf("XDG_CONFIG_HOME: %d %q", r.code, r.out)
	}
	if c, raw := readRecorded(t, filepath.Join(xdg, "shipelle", "config.json")); c.Default != "alpha" || c.Environments["alpha"].Server != alpha.URL {
		t.Fatalf("recorded %s", raw)
	}
}
