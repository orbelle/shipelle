package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakeDownloads struct {
	name    string
	version string
	binary  []byte
	sha     string
	failBin bool
	hits    atomic.Int32
	srv     *httptest.Server
}

func newFakeDownloads(t *testing.T, version string) *fakeDownloads {
	f := &fakeDownloads{name: platformFile(), version: version, binary: []byte("new dev " + version)}
	h := sha256.Sum256(f.binary)
	f.sha = hex.EncodeToString(h[:])
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		w.Header().Set(VersionHeader, f.version)
		switch r.URL.Path {
		case "/download/":
			files := []map[string]string{{"name": "dev-plan9-amd64", "sha256": "00", "url": "/download/dev-plan9-amd64"}}
			if f.sha != "" {
				files = append(files, map[string]string{"name": f.name, "sha256": f.sha, "url": "/download/" + f.name})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"version": f.version, "files": files, "sums": "/download/SHA256SUMS"})
		case "/download/" + f.name:
			if f.failBin {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(f.binary)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func installedCLI(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "dev")
	if err := os.WriteFile(p, []byte("old dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	return p
}

func stampVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

func updateDeps(url, exe string, extra map[string]string) deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": url}
	for k, v := range extra {
		env[k] = v
	}
	return deps{
		http:       http.DefaultClient,
		getenv:     func(k string) string { return env[k] },
		executable: func() (string, error) { return exe, nil },
	}
}

func runUpdate(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, append([]string{"update"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func untouched(t *testing.T, p string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil || string(b) != "old dev" {
		t.Fatalf("the installed dev changed: %q %v", b, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("update left files beside the binary: %v", names)
	}
}

func TestUpdateReplacesBinary(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	exe := installedCLI(t)
	code, out, errOut := runUpdate(updateDeps(f.srv.URL, exe, nil))
	if code != 0 || errOut != "" {
		t.Fatalf("update: %d %q", code, errOut)
	}
	if out != "updated shipelle v0.1.57 -> v0.1.92 ("+exe+")\n" {
		t.Fatalf("update output: %q", out)
	}
	b, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(b, f.binary) {
		t.Fatalf("binary not replaced: %q %v", b, err)
	}
	if st, _ := os.Stat(exe); st.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v", st.Mode())
	}
	if entries, _ := os.ReadDir(filepath.Dir(exe)); len(entries) != 1 {
		t.Fatalf("update left files beside the binary: %v", entries)
	}
}

func TestUpdateFollowsSymlink(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	exe := installedCLI(t)
	link := filepath.Join(t.TempDir(), "dev")
	if err := os.Symlink(exe, link); err != nil {
		t.Skip(err)
	}
	if code, _, errOut := runUpdate(updateDeps(f.srv.URL, link, nil)); code != 0 {
		t.Fatalf("update: %d %q", code, errOut)
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, f.binary) {
		t.Fatalf("the link's target was not replaced: %q", b)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v %v", st, err)
	}
}

func TestUpdateJSON(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	exe := installedCLI(t)
	code, out, _ := runUpdate(updateDeps(f.srv.URL, exe, nil), "--json")
	var got updateResult
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("update --json: %d %q", code, out)
	}
	if got != (updateResult{Path: exe, Current: "v0.1.57", Server: "v0.1.92", UpdateAvailable: true, Updated: true}) {
		t.Fatalf("update --json: %+v", got)
	}
}

func TestUpdateAlreadyCurrent(t *testing.T) {
	stampVersion(t, "v0.1.92")
	f := newFakeDownloads(t, "v0.1.92")
	exe := installedCLI(t)
	before, _ := os.Stat(exe)
	code, out, errOut := runUpdate(updateDeps(f.srv.URL, exe, nil))
	if code != 0 || errOut != "" || out != "shipelle v0.1.92 is current with the shipelle server ("+exe+")\n" {
		t.Fatalf("current: %d %q %q", code, out, errOut)
	}
	untouched(t, exe)
	if after, _ := os.Stat(exe); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("the binary was rewritten")
	}
	code, out, _ = runUpdate(updateDeps(f.srv.URL, exe, nil), "--json")
	if code != 0 || !strings.Contains(out, `"update_available": false`) || !strings.Contains(out, `"updated": false`) {
		t.Fatalf("current --json: %d %q", code, out)
	}
	untouched(t, exe)
}

func TestUpdateCheckOnly(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	exe := installedCLI(t)
	code, out, _ := runUpdate(updateDeps(f.srv.URL, exe, nil), "--check")
	if code != 0 || out != "shipelle v0.1.57, the shipelle server runs v0.1.92: shipelle update installs it ("+exe+")\n" {
		t.Fatalf("--check: %d %q", code, out)
	}
	untouched(t, exe)
	code, out, _ = runUpdate(updateDeps(f.srv.URL, exe, nil), "--check", "--json")
	var got updateResult
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || !got.UpdateAvailable || got.Updated || got.Server != "v0.1.92" {
		t.Fatalf("--check --json: %d %q", code, out)
	}
	untouched(t, exe)
}

func TestUpdateRespectsServerURL(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	exe := installedCLI(t)
	if code, _, errOut := runUpdate(updateDeps(f.srv.URL, exe, nil), "--check"); code != 0 {
		t.Fatalf("--check: %d %q", code, errOut)
	}
	if f.hits.Load() == 0 {
		t.Fatal("update did not read SHIPELLE_SERVER_URL's /download/")
	}
}

func TestUpdateChecksumMismatch(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	f.sha = strings.Repeat("ab", 32)
	exe := installedCLI(t)
	code, out, errOut := runUpdate(updateDeps(f.srv.URL, exe, nil))
	if code != 1 || out != "" || !strings.Contains(errOut, "checksum mismatch for "+platformFile()) || !strings.Contains(errOut, "the installed shipelle is unchanged") {
		t.Fatalf("mismatch: %d %q %q", code, out, errOut)
	}
	untouched(t, exe)
}

func TestUpdateDownloadFails(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	f.failBin = true
	exe := installedCLI(t)
	code, _, errOut := runUpdate(updateDeps(f.srv.URL, exe, nil))
	if code != 1 || !strings.Contains(errOut, "download of "+platformFile()+" failed: HTTP 500") {
		t.Fatalf("failed download: %d %q", code, errOut)
	}
	untouched(t, exe)
	f.srv.Close()
	code, _, errOut = runUpdate(updateDeps(f.srv.URL, exe, nil))
	if code != 1 || !strings.Contains(errOut, "cannot read "+f.srv.URL+"/download/") {
		t.Fatalf("unreachable server: %d %q", code, errOut)
	}
	untouched(t, exe)
}

func TestUpdateNoBuildForPlatform(t *testing.T) {
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	f.sha = ""
	exe := installedCLI(t)
	code, _, errOut := runUpdate(updateDeps(f.srv.URL, exe, nil))
	if code != 1 || !strings.Contains(errOut, "serves no "+platformFile()) {
		t.Fatalf("no build: %d %q", code, errOut)
	}
	untouched(t, exe)
}

func TestUpdateUnwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only directory")
	}
	stampVersion(t, "v0.1.57")
	f := newFakeDownloads(t, "v0.1.92")
	exe := installedCLI(t)
	dir := filepath.Dir(exe)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	code, _, errOut := runUpdate(updateDeps(f.srv.URL, exe, nil))
	if code != 1 || !strings.Contains(errOut, "cannot write "+dir) || !strings.Contains(errOut, "install with curl -fsSL "+f.srv.URL+"/download/install.sh | bash -s -- --from "+f.srv.URL) {
		t.Fatalf("unwritable: %d %q", code, errOut)
	}
	untouched(t, exe)
}

func TestUpdateUsage(t *testing.T) {
	if code, _, errOut := runUpdate(deps{}, "extra"); code != 2 || !strings.Contains(errOut, "shipelle: usage: shipelle update [--check] [--env NAME] [--json]") {
		t.Fatalf("usage: %d %q", code, errOut)
	}
}
