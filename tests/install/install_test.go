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
	"sync"
	"testing"
)

const fakeUname = `#!/bin/sh
case "$1" in
  -s) echo "$FAKE_OS" ;;
  -m) echo "$FAKE_ARCH" ;;
esac
`

const fakeAz = `#!/bin/sh
echo "$@" >> "$FAKE_LOG"
exit 1
`

const fakeCurl = `#!/bin/sh
echo "$@" >> "$FAKE_CURL_LOG"
exit 22
`

type result struct {
	code      int
	out       string
	dir       string
	azArgs    string
	curlArgs  string
	installed []string
	home      string
}

func (r result) added(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.home, "added"))
	if err != nil {
		return ""
	}
	return string(b)
}

func run(t *testing.T, osName, arch string, extraEnv []string, args ...string) result {
	t.Helper()
	return runWith(t, nil, osName, arch, extraEnv, args...)
}

func runWith(t *testing.T, fakes map[string]string, osName, arch string, extraEnv []string, args ...string) result {
	t.Helper()
	bin := t.TempDir()
	all := map[string]string{"uname": fakeUname, "az": fakeAz}
	for name, body := range fakes {
		all[name] = body
	}
	for name, body := range all {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "bin")
	log := filepath.Join(t.TempDir(), "az.log")
	curlLog := filepath.Join(t.TempDir(), "curl.log")
	script, err := filepath.Abs("../../scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cmd := exec.Command("bash", append([]string{script, "--dir", dir}, args...)...)
	cmd.Env = append([]string{
		"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + t.TempDir(),
		"FAKE_OS=" + osName, "FAKE_ARCH=" + arch, "FAKE_LOG=" + log, "FAKE_CURL_LOG=" + curlLog,
	}, extraEnv...)
	out, err := cmd.CombinedOutput()
	r := result{out: string(out), dir: dir, home: home}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(log); err == nil {
		r.azArgs = string(b)
	}
	if b, err := os.ReadFile(curlLog); err == nil {
		r.curlArgs = string(b)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		r.installed = append(r.installed, e.Name())
	}
	return r
}

func needCurl(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
}

func TestInstallPlatform(t *testing.T) {
	needCurl(t)
	srv := newFakeServer(t, "v1.2.3", false)
	env := []string{"SHIPELLE_SERVER_URL=" + srv.URL}
	cases := []struct{ os, arch, target, from string }{
		{"Linux", "x86_64", "shipelle", "shipelle-linux-amd64"},
		{"Linux", "aarch64", "shipelle", "shipelle-linux-arm64"},
		{"Darwin", "x86_64", "shipelle", "shipelle-darwin-amd64"},
		{"Darwin", "arm64", "shipelle", "shipelle-darwin-arm64"},
		{"MINGW64_NT-10.0", "x86_64", "shipelle.exe", "shipelle-windows-amd64.exe"},
		{"MSYS_NT-10.0", "amd64", "shipelle.exe", "shipelle-windows-amd64.exe"},
	}
	for _, c := range cases {
		r := run(t, c.os, c.arch, env)
		if r.code != 0 {
			t.Fatalf("%s/%s: exit %d: %s", c.os, c.arch, r.code, r.out)
		}
		if strings.Join(r.installed, ",") != c.target {
			t.Errorf("%s/%s installed %v, want only %s", c.os, c.arch, r.installed, c.target)
		}
		if !strings.Contains(r.out, "installed "+filepath.Join(r.dir, c.target)+": shipelle v1.2.3 ("+c.from+" from server)") {
			t.Errorf("%s/%s: wrong binary or no version line: %s", c.os, c.arch, r.out)
		}
		if info, err := os.Stat(filepath.Join(r.dir, c.target)); err != nil || info.Mode().Perm() != 0o755 {
			t.Errorf("%s/%s: %s mode %v %v", c.os, c.arch, c.target, info, err)
		}
		if r.azArgs != "" {
			t.Errorf("%s/%s: called az: %q", c.os, c.arch, r.azArgs)
		}
	}
	srv.mu.Lock()
	before := len(srv.hits)
	srv.mu.Unlock()
	for _, c := range [][2]string{{"MINGW64_NT-10.0", "aarch64"}, {"Linux", "riscv64"}, {"FreeBSD", "x86_64"}, {"Linux", "i686"}} {
		r := run(t, c[0], c[1], env)
		if r.code != 2 || !strings.Contains(r.out, "no shipelle build for") || r.azArgs != "" || len(r.installed) != 0 {
			t.Errorf("%s/%s: want exit 2 before any download, got %d %q az=%q", c[0], c[1], r.code, r.out, r.azArgs)
		}
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.hits) != before {
		t.Errorf("an unsupported platform reached the server: %v", srv.hits[before:])
	}
}

func TestInstallNeedsAServer(t *testing.T) {
	r := runWith(t, map[string]string{"curl": fakeCurl}, "Linux", "x86_64", nil)
	if r.code != 2 || !strings.Contains(r.out, "no shipelle server: give --from <shipelle server URL>") || len(r.installed) != 0 {
		t.Fatalf("no --from or SHIPELLE_SERVER_URL: %d %q", r.code, r.out)
	}
	if r.curlArgs != "" || r.azArgs != "" || r.added(t) != "" {
		t.Errorf("went on without a server: curl %q az %q added %q", r.curlArgs, r.azArgs, r.added(t))
	}
}

func TestInstallRefusesBadArgs(t *testing.T) {
	for _, args := range [][]string{{"--version", "v1.2.3"}, {"--version", "1.2"}, {"--bogus"}, {"--dir"}} {
		r := runWith(t, map[string]string{"curl": fakeCurl}, "Linux", "x86_64", nil, args...)
		if r.code != 2 || r.azArgs != "" || r.curlArgs != "" {
			t.Errorf("%v: want exit 2 before any download, got %d %q", args, r.code, r.out)
		}
	}
}

var platforms = []string{"shipelle-linux-amd64", "shipelle-linux-arm64", "shipelle-darwin-amd64", "shipelle-darwin-arm64", "shipelle-windows-amd64.exe"}

func fakeCLI(version string) string {
	return "#!/bin/sh\nif [ \"$1 $2\" = \"env add\" ]; then echo \"$3\" >>\"$HOME/added\"; echo \"added environment\"; exit 0; fi\necho \"" + version + "\"\n"
}

type fakeServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits []string
}

func newFakeServer(t *testing.T, version string, tamper bool, archived ...string) *fakeServer {
	t.Helper()
	files := map[string]string{}
	for _, v := range append([]string{version}, archived...) {
		var sums strings.Builder
		for _, f := range platforms {
			body := fakeCLI("shipelle " + v + " (" + f + " from server)")
			files[v+"/"+f] = body
			if v == version {
				files[f] = body
			}
			h := sha256.Sum256([]byte(body))
			sums.WriteString(hex.EncodeToString(h[:]) + "  " + f + "\n")
		}
		files[v+"/SHA256SUMS"] = sums.String()
		if v == version {
			files["SHA256SUMS"] = sums.String()
		}
	}
	if tamper {
		files["shipelle-linux-amd64"] += "tampered\n"
	}
	versions := append([]string{version}, archived...)
	fs := &fakeServer{}
	fs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.hits = append(fs.hits, r.URL.Path)
		fs.mu.Unlock()
		if r.URL.Path == "/download/" {
			_ = json.NewEncoder(w).Encode(map[string]any{"version": version, "files": []any{}, "versions": versions})
			return
		}
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/download/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(fs.Close)
	return fs
}

func TestInstallFromServer(t *testing.T) {
	needCurl(t)
	srv := newFakeServer(t, "v1.4.0", false)
	cases := []struct{ os, arch, target, from string }{
		{"Linux", "x86_64", "shipelle", "shipelle-linux-amd64"},
		{"Linux", "aarch64", "shipelle", "shipelle-linux-arm64"},
		{"Darwin", "x86_64", "shipelle", "shipelle-darwin-amd64"},
		{"Darwin", "arm64", "shipelle", "shipelle-darwin-arm64"},
		{"MINGW64_NT-10.0", "x86_64", "shipelle.exe", "shipelle-windows-amd64.exe"},
	}
	for _, c := range cases {
		r := run(t, c.os, c.arch, nil, "--from", srv.URL+"/")
		if r.code != 0 || r.azArgs != "" || strings.Join(r.installed, ",") != c.target ||
			!strings.Contains(r.out, ": shipelle v1.4.0 ("+c.from+" from server)") {
			t.Fatalf("%s/%s --from: %d %q az=%q %v", c.os, c.arch, r.code, r.out, r.azArgs, r.installed)
		}
		if got := r.added(t); got != srv.URL+"\n" {
			t.Errorf("%s/%s: the installed shipelle was asked to add %q, want %s once", c.os, c.arch, got, srv.URL)
		}
	}
	r := run(t, "Linux", "x86_64", []string{"SHIPELLE_SERVER_URL=" + srv.URL})
	if r.code != 0 || r.azArgs != "" || !strings.Contains(r.out, "(shipelle-linux-amd64 from server)") || r.added(t) != srv.URL+"\n" {
		t.Fatalf("SHIPELLE_SERVER_URL: %d %q az=%q added %q", r.code, r.out, r.azArgs, r.added(t))
	}
	r = run(t, "Linux", "x86_64", nil, "--from", srv.URL, "--version", "1.4.0")
	if r.code != 0 || !strings.Contains(r.out, "shipelle v1.4.0") {
		t.Fatalf("matching --version: %d %q", r.code, r.out)
	}
	want := map[string]bool{"/download/": true, "/download/SHA256SUMS": true, "/download/shipelle-linux-amd64": true}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, h := range srv.hits {
		if !strings.HasPrefix(h, "/download/") {
			t.Errorf("unexpected request %s", h)
		}
		delete(want, h)
	}
	if len(want) != 0 {
		t.Errorf("never fetched %v", want)
	}
}

func TestInstallFromServerRefuses(t *testing.T) {
	needCurl(t)
	bad := newFakeServer(t, "v1.4.0", true)
	r := run(t, "Linux", "x86_64", nil, "--from", bad.URL)
	if r.code != 1 || !strings.Contains(r.out, "checksum mismatch") || len(r.installed) != 0 || r.added(t) != "" {
		t.Fatalf("tampered: %d %q %v %q", r.code, r.out, r.installed, r.added(t))
	}
	good := newFakeServer(t, "v1.4.0", false, "v1.3.0")
	r = run(t, "Linux", "x86_64", nil, "--from", good.URL, "--version", "1.2.0")
	if r.code != 2 || !strings.Contains(r.out, "does not serve shipelle 1.2.0; it serves: v1.4.0 v1.3.0") || len(r.installed) != 0 {
		t.Fatalf("missing version: %d %q", r.code, r.out)
	}
	gone := newFakeServer(t, "v1.4.0", false)
	gone.Close()
	r = run(t, "Linux", "x86_64", nil, "--from", gone.URL)
	if r.code != 1 || !strings.Contains(r.out, "has no shipelle downloads") || len(r.installed) != 0 || r.azArgs != "" {
		t.Fatalf("unreachable: %d %q", r.code, r.out)
	}
	for _, u := range []string{"ftp://example", "file:///etc", "shipelle.example.com", `https://shipelle.example.com/"x`, `https://shipelle.example.com\x`} {
		r = run(t, "Linux", "x86_64", nil, "--from", u)
		if r.code != 2 || !strings.Contains(r.out, "must be an http(s) URL") || r.azArgs != "" {
			t.Errorf("%s: %d %q", u, r.code, r.out)
		}
	}
}

func TestImageBuildsShipelleThroughBuildShipelle(t *testing.T) {
	b, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "build-shipelle.sh") {
		t.Errorf("the Dockerfile does not build shipelle through scripts/build-shipelle.sh")
	}
	if !strings.Contains(string(b), "COPY --from=build /dist /dist") || !strings.Contains(string(b), "/dist/install.sh") {
		t.Errorf("the image does not carry /dist")
	}
	if !strings.Contains(string(b), "ARG ARCHIVE_FROM=\n") || !strings.Contains(string(b), "ARG ARCHIVE_KEEP=5") ||
		!strings.Contains(string(b), "/out/shipelle-dist-archive --from") {
		t.Errorf("the image does not archive earlier versions from the ARCHIVE_FROM a build passes, with no default server")
	}
	for f, want := range map[string]string{
		"../../.github/workflows/ci.yml": "--build-arg ARCHIVE_FROM= ",
		"../e2e/compose.yaml":            "ARCHIVE_FROM: \"\"",
	} {
		c, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(c), want) {
			t.Errorf("%s does not turn the archive off for CI: %v", f, err)
		}
	}
	if img, err := os.ReadFile("../../.github/workflows/image.yml"); err != nil || strings.Contains(string(img), "ARCHIVE_") {
		t.Errorf(".github/workflows/image.yml must keep the archive defaults: %v", err)
	}
}

func TestBuildShipelle(t *testing.T) {
	if testing.Short() {
		t.Skip("cross-compiles shipelle five times")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not installed")
	}
	out := t.TempDir()
	cmd := exec.Command("bash", "../../scripts/build-shipelle.sh", "v0.0.0-test", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build-shipelle: %v %s", err, b)
	}
	for _, f := range append([]string{"SHA256SUMS"}, platforms...) {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if entries, err := os.ReadDir(out); err != nil || len(entries) != len(platforms)+1 {
		t.Errorf("the download files are %v %v, want one for each platform and their sums", entries, err)
	}
	check := exec.Command("sha256sum", "-c", "SHA256SUMS")
	check.Dir = out
	if b, err := check.CombinedOutput(); err != nil || strings.Count(string(b), ": OK") != len(platforms) {
		t.Fatalf("sums do not verify: %v %s", err, b)
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		b, err := exec.Command(filepath.Join(out, "shipelle-linux-amd64"), "--version").Output()
		if err != nil || strings.TrimSpace(string(b)) != "shipelle v0.0.0-test" {
			t.Fatalf("version: %v %q", err, b)
		}
	}
}

func TestShellcheck(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck not installed")
	}
	cmd := exec.Command("shellcheck", "../../scripts/install.sh", "../../scripts/build-shipelle.sh")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("shellcheck: %v\n%s", err, b)
	}
}

func TestInstallArchivedVersion(t *testing.T) {
	needCurl(t)
	srv := newFakeServer(t, "v1.4.0", false, "v1.3.0")
	r := run(t, "Linux", "x86_64", nil, "--from", srv.URL, "--version", "1.3.0")
	if r.code != 0 || !strings.Contains(r.out, "shipelle v1.3.0 (shipelle-linux-amd64 from server)") || strings.Join(r.installed, ",") != "shipelle" {
		t.Fatalf("archived --version: %d %q %v", r.code, r.out, r.installed)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	hits := strings.Join(srv.hits, " ")
	if !strings.Contains(hits, "/download/v1.3.0/SHA256SUMS") || !strings.Contains(hits, "/download/v1.3.0/shipelle-linux-amd64") {
		t.Fatalf("not fetched from the versioned path: %v", srv.hits)
	}
}

func TestImageHoldsOnlyShipelle(t *testing.T) {
	b, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	d := string(b)
	for _, want := range []string{
		"-o /out/root/shipelle ./cmd/shipelle\n",
		"-o /out/root/shipelle-server ./cmd/shipelle-server\n",
		"COPY --from=build /out/root/ /\n",
		"ENTRYPOINT [\"/shipelle\"]\n",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("the Dockerfile lacks %q", want)
		}
	}
	if strings.Contains(d, "ln -s") {
		t.Error("the image holds an alias")
	}
	run, err := os.ReadFile("../e2e/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(run), "for entry in /shipelle /shipelle-server; do") {
		t.Error("the e2e does not run both of the built image's commands")
	}
}
