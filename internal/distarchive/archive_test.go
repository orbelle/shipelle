package distarchive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var platforms = []string{"shipelle-darwin-amd64", "shipelle-linux-amd64", "shipelle-windows-amd64.exe"}

type origin struct {
	live      string
	versions  []string
	versioned bool
	files     map[string]string
	hits      []string
}

func newOrigin(t *testing.T, live string, archived []string, versioned bool) (*origin, *httptest.Server) {
	t.Helper()
	o := &origin{live: live, versions: append([]string{live}, archived...), versioned: versioned, files: map[string]string{}}
	for _, v := range o.versions {
		var sums strings.Builder
		for _, p := range platforms {
			body := "shipelle " + v + " " + p
			h := sha256.Sum256([]byte(body))
			sums.WriteString(hex.EncodeToString(h[:]) + "  " + p + "\n")
			o.files["/download/"+v+"/"+p] = body
			if v == live {
				o.files["/download/"+p] = body
			}
		}
		o.files["/download/"+v+"/SHA256SUMS"] = sums.String()
		if v == live {
			o.files["/download/SHA256SUMS"] = sums.String()
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.hits = append(o.hits, r.URL.Path)
		w.Header().Set("X-Shipelle-Version", o.live)
		if r.URL.Path == "/download/" {
			idx := map[string]any{"version": o.live}
			if o.versioned {
				idx["versions"] = o.versions
			}
			_ = json.NewEncoder(w).Encode(idx)
			return
		}
		if !o.versioned && strings.Count(r.URL.Path, "/") > 2 {
			http.NotFound(w, r)
			return
		}
		body, ok := o.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return o, srv
}

func archived(t *testing.T, out string) []string {
	t.Helper()
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestChooseKeepsNewestBySemver(t *testing.T) {
	got := Choose([]string{"v0.1.9", "v0.1.10", "v0.1.128", "v0.2.0", "dev", "v1", "v0.1.10", "v0.1.127"}, "v0.2.0", 3)
	if strings.Join(got, ",") != "v0.1.128,v0.1.127,v0.1.10" {
		t.Fatalf("choose: %v", got)
	}
	if got := Choose([]string{"v0.1.1"}, "", 0); len(got) != 0 {
		t.Fatalf("keep 0: %v", got)
	}
}

func TestArchiveFromVersionedServer(t *testing.T) {
	_, srv := newOrigin(t, "v0.1.129", []string{"v0.1.128", "v0.1.127", "v0.1.9", "v0.1.10"}, true)
	out := t.TempDir()
	got, err := Archive(context.Background(), srv.Client(), srv.URL+"/", "v0.1.130", 3, out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "v0.1.129,v0.1.128,v0.1.127" || strings.Join(archived(t, out), ",") != "v0.1.127,v0.1.128,v0.1.129" {
		t.Fatalf("archived %v, dirs %v", got, archived(t, out))
	}
	for _, v := range got {
		sums, err := os.ReadFile(filepath.Join(out, v, "SHA256SUMS"))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range platforms {
			b, err := os.ReadFile(filepath.Join(out, v, p))
			h := sha256.Sum256(b)
			if err != nil || string(b) != "shipelle "+v+" "+p || !strings.Contains(string(sums), hex.EncodeToString(h[:])+"  "+p) {
				t.Errorf("%s/%s: %v %q", v, p, err, b)
			}
		}
	}
}

func TestArchiveSkipsOwnVersion(t *testing.T) {
	_, srv := newOrigin(t, "v0.1.129", []string{"v0.1.128"}, true)
	out := t.TempDir()
	got, err := Archive(context.Background(), srv.Client(), srv.URL, "v0.1.129", 5, out)
	if err != nil || strings.Join(got, ",") != "v0.1.128" {
		t.Fatalf("own version: %v %v", got, err)
	}
}

func TestArchiveFromServerWithoutVersionedPaths(t *testing.T) {
	o, srv := newOrigin(t, "v0.1.128", nil, false)
	out := t.TempDir()
	got, err := Archive(context.Background(), srv.Client(), srv.URL, "v0.1.129", 5, out)
	if err != nil || strings.Join(got, ",") != "v0.1.128" {
		t.Fatalf("old server: %v %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "v0.1.128", "shipelle-linux-amd64")); string(b) != "shipelle v0.1.128 shipelle-linux-amd64" {
		t.Fatalf("old server binary: %q", b)
	}
	if !strings.Contains(strings.Join(o.hits, " "), "/download/SHA256SUMS") {
		t.Fatalf("no fallback to the root sums: %v", o.hits)
	}
}

func TestArchiveFails(t *testing.T) {
	o, srv := newOrigin(t, "v0.1.129", []string{"v0.1.128"}, true)
	o.files["/download/v0.1.128/shipelle-linux-amd64"] = "tampered"
	out := t.TempDir()
	if _, err := Archive(context.Background(), srv.Client(), srv.URL, "v0.1.130", 5, out); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("tampered: %v", err)
	}
	for _, n := range archived(t, out) {
		if n == "v0.1.128" || strings.HasPrefix(n, ".") {
			t.Errorf("a failed version left %s", n)
		}
	}

	o2, srv2 := newOrigin(t, "v0.1.129", []string{"v0.1.128"}, true)
	o2.files["/download/v0.1.128/SHA256SUMS"] += strings.Repeat("a", 64) + "  ../../etc/passwd\n"
	if _, err := Archive(context.Background(), srv2.Client(), srv2.URL, "v0.1.130", 5, t.TempDir()); err == nil || !strings.Contains(err.Error(), "names no shipelle binary") {
		t.Fatalf("bad name: %v", err)
	}

	o3, srv3 := newOrigin(t, "v0.1.129", []string{"v0.1.128"}, true)
	delete(o3.files, "/download/v0.1.128/SHA256SUMS")
	if _, err := Archive(context.Background(), srv3.Client(), srv3.URL, "v0.1.130", 5, t.TempDir()); err == nil {
		t.Fatal("a retained version with no sums archived")
	}

	o4, srv4 := newOrigin(t, "dev", nil, true)
	_ = o4
	if _, err := Archive(context.Background(), srv4.Client(), srv4.URL, "v0.1.130", 5, t.TempDir()); err == nil || !strings.Contains(err.Error(), "names no release version") {
		t.Fatalf("dev server: %v", err)
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if _, err := Archive(context.Background(), http.DefaultClient, gone.URL, "v0.1.130", 5, t.TempDir()); err == nil {
		t.Fatal("unreachable origin archived")
	}
	for _, u := range []string{"ftp://shipelle", "shipelle.example.org", "file:///dist"} {
		if _, err := Archive(context.Background(), http.DefaultClient, u, "v0.1.130", 5, t.TempDir()); err == nil || !strings.Contains(err.Error(), "http(s) URL") {
			t.Errorf("%s: %v", u, err)
		}
	}
}
