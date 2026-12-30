package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var distNames = []string{"shipelle-linux-amd64", "shipelle-linux-arm64", "shipelle-darwin-amd64", "shipelle-darwin-arm64", "shipelle-windows-amd64.exe"}

func newDist(t *testing.T) (string, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	sums := map[string]string{}
	var lines strings.Builder
	for _, n := range distNames {
		body := []byte("binary " + n)
		if err := os.WriteFile(filepath.Join(dir, n), body, 0o644); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(body)
		sums[n] = hex.EncodeToString(h[:])
		lines.WriteString(sums[n] + "  " + n + "\n")
	}
	files := map[string]string{
		sumsFile:       lines.String(),
		installFile:    "#!/usr/bin/env bash\n",
		"unlisted.txt": "not for download",
	}
	for n, body := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, sums
}

func newDownloadServer(t *testing.T, dist string) *httptest.Server {
	t.Helper()
	is := newIssuer(t)
	s := &Server{
		Env:     "dev",
		Auth:    NewAuthenticator(is.config(), is.srv.Client()),
		Log:     slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Version: "v1.4.0",
		Dist:    dist,
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func TestDownloadServesEachFile(t *testing.T) {
	t.Parallel()
	dist, _ := newDist(t)
	srv := newDownloadServer(t, dist)
	for _, n := range append([]string{sumsFile, installFile}, distNames...) {
		want, err := os.ReadFile(filepath.Join(dist, n))
		if err != nil {
			t.Fatal(err)
		}
		resp, body := get(t, srv.URL+"/download/"+n)
		if resp.StatusCode != 200 || body != string(want) {
			t.Fatalf("%s: %d %q", n, resp.StatusCode, body)
		}
		ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition")
		switch n {
		case sumsFile:
			if !strings.HasPrefix(ct, "text/plain") {
				t.Errorf("%s content type %q", n, ct)
			}
		case installFile:
			if !strings.HasPrefix(ct, "text/x-shellscript") {
				t.Errorf("%s content type %q", n, ct)
			}
		default:
			if ct != "application/octet-stream" || cd != `attachment; filename="`+n+`"` {
				t.Errorf("%s headers %q %q", n, ct, cd)
			}
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", n)
		}
	}
}

func TestDownloadRefuses(t *testing.T) {
	t.Parallel()
	dist, _ := newDist(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(dist), "secret"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newDownloadServer(t, dist)
	for _, p := range []string{
		"/download/shipelle-plan9-amd64", "/download/unlisted.txt", "/download/..%2Fsecret", "/download/%2e%2e%2fsecret",
		"/download/..%2F..%2Fgo.mod", "/download/sub/shipelle-linux-amd64", "/download/shipelle-linux-amd64/", "/download/%2e%2e",
	} {
		resp, body := get(t, srv.URL+p)
		if resp.StatusCode == 200 || strings.Contains(body, "outside") || strings.Contains(body, "not for download") {
			t.Errorf("%s: %d %q", p, resp.StatusCode, body)
		}
	}
	resp, err := http.Post(srv.URL+"/download/shipelle-linux-amd64", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", resp.StatusCode)
	}
}

func TestDownloadIndex(t *testing.T) {
	t.Parallel()
	dist, sums := newDist(t)
	srv := newDownloadServer(t, dist)
	_, health := get(t, srv.URL+"/healthz")
	var h struct{ Version string }
	if err := json.Unmarshal([]byte(health), &h); err != nil {
		t.Fatal(err)
	}
	resp, body := get(t, srv.URL+"/download/")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("index: %d %s", resp.StatusCode, body)
	}
	var idx struct {
		Version string
		Sums    string
		Install string
		Files   []distFile
	}
	if err := json.Unmarshal([]byte(body), &idx); err != nil {
		t.Fatal(err)
	}
	if idx.Version != h.Version || idx.Version != "v1.4.0" || idx.Sums != "/download/SHA256SUMS" || idx.Install != "/download/install.sh" {
		t.Fatalf("index: %+v healthz %q", idx, h.Version)
	}
	if len(idx.Files) != len(distNames) {
		t.Fatalf("files: %+v", idx.Files)
	}
	for _, f := range idx.Files {
		if sums[f.Name] == "" || f.SHA256 != sums[f.Name] || f.URL != "/download/"+f.Name {
			t.Errorf("file %+v, want sha %s", f, sums[f.Name])
		}
		_, b := get(t, srv.URL+f.URL)
		got := sha256.Sum256([]byte(b))
		if hex.EncodeToString(got[:]) != f.SHA256 {
			t.Errorf("%s: served bytes do not match its sum", f.Name)
		}
	}
	if strings.Contains(body, "unlisted") {
		t.Fatalf("index lists an unlisted file: %s", body)
	}
}

func TestDownloadNoDist(t *testing.T) {
	t.Parallel()
	srv := newDownloadServer(t, filepath.Join(t.TempDir(), "none"))
	for _, p := range []string{"/download/", "/download/SHA256SUMS", "/download/install.sh", "/download/shipelle-linux-amd64"} {
		if resp, _ := get(t, srv.URL+p); resp.StatusCode != 404 {
			t.Errorf("%s with no dist: %d", p, resp.StatusCode)
		}
	}
	if resp, _ := get(t, srv.URL+"/healthz"); resp.StatusCode != 200 {
		t.Fatalf("healthz: %d", resp.StatusCode)
	}
	if resp, _ := getWith(t, srv.URL+"/v1/apps", marked(http.Header{})); resp.StatusCode != 401 {
		t.Fatalf("api still needs a token: %d", resp.StatusCode)
	}
}

func TestConfigDist(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || c.Dist != "/dist" {
		t.Fatalf("default dist: %v %q", err, c.Dist)
	}
	env["SHIPELLE_SERVER_DIST"] = " /opt/dist "
	c, _ = ConfigFromEnv(func(k string) string { return env[k] })
	if c.Dist != "/opt/dist" {
		t.Fatalf("dist: %q", c.Dist)
	}
}

func TestVersionHeader(t *testing.T) {
	t.Parallel()
	dist, _ := newDist(t)
	srv := newDownloadServer(t, dist)
	for _, p := range []string{"/healthz", "/download/", "/download/shipelle-linux-amd64", "/v1/apps", "/"} {
		resp, _ := get(t, srv.URL+p)
		if got := resp.Header.Get("X-Shipelle-Version"); got != "v1.4.0" {
			t.Errorf("%s (%d): X-Shipelle-Version %q", p, resp.StatusCode, got)
		}
	}
}

func addVersion(t *testing.T, dist, v string, withSums bool) map[string]string {
	t.Helper()
	dir := filepath.Join(dist, v)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sums := map[string]string{}
	var lines strings.Builder
	for _, n := range distNames {
		body := []byte(v + " binary " + n)
		if err := os.WriteFile(filepath.Join(dir, n), body, 0o644); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(body)
		sums[n] = hex.EncodeToString(h[:])
		lines.WriteString(sums[n] + "  " + n + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "unlisted.txt"), []byte("not for download"), 0o644); err != nil {
		t.Fatal(err)
	}
	if withSums {
		if err := os.WriteFile(filepath.Join(dir, sumsFile), []byte(lines.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return sums
}

func TestDownloadVersioned(t *testing.T) {
	t.Parallel()
	dist, current := newDist(t)
	old := map[string]map[string]string{
		"v1.3.9":  addVersion(t, dist, "v1.3.9", true),
		"v1.3.10": addVersion(t, dist, "v1.3.10", true),
	}
	old["v1.4.0"] = current
	srv := newDownloadServer(t, dist)
	for v, sums := range old {
		resp, body := get(t, srv.URL+"/download/"+v+"/"+sumsFile)
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
			t.Fatalf("%s sums: %d %s", v, resp.StatusCode, body)
		}
		for _, n := range distNames {
			if !strings.Contains(body, sums[n]+"  "+n) {
				t.Errorf("%s sums miss %s", v, n)
			}
			resp, b := get(t, srv.URL+"/download/"+v+"/"+n)
			got := sha256.Sum256([]byte(b))
			if resp.StatusCode != 200 || hex.EncodeToString(got[:]) != sums[n] {
				t.Errorf("%s/%s: %d, bytes do not match the sum", v, n, resp.StatusCode)
			}
			if resp.Header.Get("Content-Type") != "application/octet-stream" || resp.Header.Get("Content-Disposition") != `attachment; filename="`+n+`"` || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s/%s headers: %v", v, n, resp.Header)
			}
		}
	}
	if _, b := get(t, srv.URL+"/download/shipelle-linux-amd64"); b != "binary shipelle-linux-amd64" {
		t.Errorf("the current root path changed: %q", b)
	}
	_, body := get(t, srv.URL+"/download/")
	var idx struct {
		Version  string
		Versions []string
	}
	if err := json.Unmarshal([]byte(body), &idx); err != nil {
		t.Fatal(err)
	}
	if idx.Version != "v1.4.0" || strings.Join(idx.Versions, ",") != "v1.4.0,v1.3.10,v1.3.9" {
		t.Fatalf("index versions: %+v", idx)
	}
}

func TestDownloadVersionedMissing(t *testing.T) {
	t.Parallel()
	dist, _ := newDist(t)
	addVersion(t, dist, "v1.3.9", true)
	addVersion(t, dist, "v1.3.8", false)
	srv := newDownloadServer(t, dist)
	for _, v := range []string{"v0.0.1", "v1.3.8"} {
		resp, body := get(t, srv.URL+"/download/"+v+"/shipelle-linux-amd64")
		var miss struct {
			Error    string
			Versions []string
		}
		if err := json.Unmarshal([]byte(body), &miss); err != nil || resp.StatusCode != 404 {
			t.Fatalf("%s: %d %s", v, resp.StatusCode, body)
		}
		if miss.Error != "shipelle "+v+" is not served here" || strings.Join(miss.Versions, ",") != "v1.4.0,v1.3.9" {
			t.Errorf("%s: %+v", v, miss)
		}
	}
	for _, p := range []string{
		"/download/v1/shipelle-linux-amd64", "/download/1.3.9/shipelle-linux-amd64", "/download/v1.3.9/unlisted.txt",
		"/download/v1.3.9/install.sh", "/download/v1.3.9/..%2F..%2Fsecret", "/download/..%2Fv1.3.9/shipelle-linux-amd64",
		"/download/v1.3.9/shipelle-plan9-amd64", "/download/v1.3.8/SHA256SUMS", "/download/%2e%2e/shipelle-linux-amd64",
	} {
		resp, body := get(t, srv.URL+p)
		if resp.StatusCode == 200 || strings.Contains(body, "not for download") || strings.Contains(body, "binary") {
			t.Errorf("%s: %d %q", p, resp.StatusCode, body)
		}
	}
}

func TestDownloadVersionsWithoutArchive(t *testing.T) {
	t.Parallel()
	dist, _ := newDist(t)
	srv := newDownloadServer(t, dist)
	_, body := get(t, srv.URL+"/download/")
	if !strings.Contains(body, `"versions":["v1.4.0"]`) {
		t.Fatalf("index: %s", body)
	}
}
