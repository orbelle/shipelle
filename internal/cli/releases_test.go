package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const releasesAnswer = `{"env":"dev","app":"web","releases":[` +
	`{"version":3,"revision":"web--d3","image":"reg.example/web:v1.2","digest":"sha256:ccc","deployedAt":"2026-12-03T10:00:00Z","deployedBy":"token:0a (web)","state":"failed","serving":false},` +
	`{"version":2,"revision":"web--d2","image":"reg.example/web:v1.1","digest":"sha256:bbb","deployedAt":"2026-12-02T10:00:00Z","deployedBy":"dev@example.com","state":"complete","serving":true},` +
	`{"version":1,"revision":"web--d1","image":"reg.example/web:v1.0","digest":"","deployedAt":"2026-12-01T10:00:00Z","deployedBy":"dev@example.com","state":"complete","serving":false}]}`

func releasesDeps(t *testing.T, answers map[string]string) deps {
	t.Helper()
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			answer = `{"error":"not found"}`
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return (&fakeRelease{srv: srv}).deps()
}

func TestReleases(t *testing.T) {
	d := releasesDeps(t, map[string]string{"GET /v1/apps/web/releases": releasesAnswer})
	code, out, errOut := runCmd(d, "releases", "-a", "web")
	if code != 0 {
		t.Fatalf("%d %s", code, errOut)
	}
	var rows []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		rows = append(rows, strings.Join(strings.Fields(l), " "))
	}
	want := []string{
		"VERSION SERVING STATE IMAGE DIGEST DEPLOYED BY",
		"v3 - failed reg.example/web:v1.2 sha256:ccc 2026-12-03T10:00:00Z token:0a (web)",
		"v2 yes complete reg.example/web:v1.1 sha256:bbb 2026-12-02T10:00:00Z dev@example.com",
		"v1 - complete reg.example/web:v1.0 - 2026-12-01T10:00:00Z dev@example.com",
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("%s", out)
	}
	code, out, errOut = runCmd(d, "releases", "-a", "web", "--json")
	var got, sent any
	_ = json.Unmarshal([]byte(releasesAnswer), &sent)
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || !reflect.DeepEqual(got, sent) {
		t.Fatalf("%d %s %s", code, out, errOut)
	}
}

func TestReleasesOfNoApp(t *testing.T) {
	for _, args := range [][]string{{"releases", "-a", "web"}, {"releases", "-a", "web", "--json"}} {
		if code, out, errOut := runCmd(releasesDeps(t, nil), args...); code != 1 || out != "" || !strings.Contains(errOut, "app web not found in env dev") {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	old := releasesDeps(t, map[string]string{"GET /v1/apps/web": `{"app":{"name":"web"}}`})
	if code, _, errOut := runCmd(old, "releases", "-a", "web"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server") {
		t.Errorf("an older server: %d %q", code, errOut)
	}
	none := releasesDeps(t, map[string]string{"GET /v1/apps/web/releases": `{"env":"dev","app":"web","releases":[]}`})
	if code, out, _ := runCmd(none, "releases", "-a", "web"); code != 0 || !strings.Contains(out, "no releases of web are recorded") {
		t.Errorf("no releases: %d %q", code, out)
	}
	for _, args := range [][]string{{"releases"}, {"releases", "web"}, {"releases", "-a", "Bad"}} {
		if code, _, _ := runCmd(none, args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}
