package cli

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestImagesPrune(t *testing.T) {
	var path, body string
	status, answer := 200, ""
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		path, body = r.Method+" "+r.URL.Path, string(raw)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	d := (&fakeRelease{srv: srv}).deps()

	answer = `{"env":"dev","app":"web","repository":"exampleregistry.azurecr.io/apps/web","dryRun":true,"kept":[{"digest":"sha256:new","tags":["v2","latest"],"created":"2026-11-02T00:00:00Z","reason":"newest"}],"removed":[],"wouldRemove":[{"digest":"sha256:old","tags":[],"created":"2026-11-01T00:00:00Z","parts":["sha256:amd"]}]}`
	code, out, errOut := runCmd(d, "images", "prune", "web", "--keep", "1", "--keep-image", "v1,sha256:abc", "--keep-image", "v0", "--dry-run")
	if code != 0 || path != "POST /v1/apps/web/images/prune" || body != `{"dryRun":true,"images":["v1","sha256:abc","v0"],"keep":1}` {
		t.Fatalf("%d %q, sent %s %s", code, errOut, path, body)
	}
	for _, want := range []string{"sha256:new 2026-11-02T00:00:00Z v2,latest (newest)", "would remove  sha256:old 2026-11-01T00:00:00Z -", "part sha256:amd", "would remove 1 image(s) of exampleregistry.azurecr.io/apps/web in env dev"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q: %s", want, out)
		}
	}

	answer = strings.NewReplacer(`"removed"`, `"wouldRemove"`, `"wouldRemove"`, `"removed"`, `"dryRun":true`, `"dryRun":false`).Replace(answer)
	code, out, _ = runCmd(d, "images", "prune", "web", "--keep", "1")
	if code != 0 || body != `{"dryRun":false,"images":[],"keep":1}` || !strings.Contains(out, "removed 1 image(s)") || strings.Contains(out, "would remove") {
		t.Errorf("%d %s, sent %s", code, out, body)
	}
	if code, out, _ = runCmd(d, "images", "prune", "web", "--keep", "1", "--json"); code != 0 || !strings.Contains(out, `"wouldRemove": []`) || !strings.Contains(out, `"digest": "sha256:old"`) {
		t.Errorf("json: %d %s", code, out)
	}

	status, answer = 409, `{"error":"apps/web has no image v9"}`
	if code, _, errOut := runCmd(d, "images", "prune", "web", "--keep", "1"); code != 1 || !strings.Contains(errOut, "apps/web has no image v9") {
		t.Errorf("refused: %d %q", code, errOut)
	}
	status = 404
	if code, _, errOut := runCmd(d, "images", "prune", "web", "--keep", "1"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Errorf("an older server: %d %q", code, errOut)
	}
	path = ""
	for _, args := range [][]string{{"images"}, {"images", "list"}, {"images", "prune", "web"}, {"images", "prune", "web", "--keep", "0"}, {"images", "prune", "--keep", "1"}, {"images", "prune", "Bad", "--keep", "1"}, {"images", "prune", "web", "--keep", "1", "--keep-image", ""}} {
		if code, _, _ := runCmd(d, args...); code != 2 || path != "" {
			t.Errorf("%v: %d, sent %s", args, code, path)
		}
	}
}
