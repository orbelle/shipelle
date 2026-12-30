package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

func runsDeps(t *testing.T, runs string) deps {
	t.Helper()
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/web":
			_, _ = w.Write([]byte(webStatus))
		case "/v1/apps/web/runs":
			if runs == "" || r.URL.Query().Get("limit") != "3" {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write([]byte(runs))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"SHIPELLE_SERVER_URL": srv.URL}
	return deps{http: srv.Client(), getenv: func(k string) string { return env[k] }, serverTokens: func() (auth.TokenSource, error) { return auth.Static("server-token"), nil }}
}

func TestRunsCommand(t *testing.T) {
	d := runsDeps(t, `{"env":"dev","app":"web","schedules":[{"name":"nightly","schedule":"0 2 * * *"}],"runs":[
		{"schedule":"nightly","run":"web-nightly-2","result":"Failed","started":"2026-12-29T02:00:00Z","ended":"2026-12-29T02:00:09Z","output":["one","two"]},
		{"schedule":"nightly","run":"web-nightly-1","result":"Succeeded","started":"2026-12-28T02:00:00Z","ended":"2026-12-28T02:01:00Z","output":[]}]}`)
	code, out, errOut := runCmd(d, "runs", "web", "--limit", "3")
	if code != 0 {
		t.Fatalf("runs: %d %q", code, errOut)
	}
	for _, want := range []string{
		"schedule nightly: 0 2 * * * (UTC)\n",
		"nightly  Failed  started 2026-12-29T02:00:00Z  ended 2026-12-29T02:00:09Z  (web-nightly-2)\n    one\n    two\n",
		"nightly  Succeeded  started 2026-12-28T02:00:00Z  ended 2026-12-28T02:01:00Z  (web-nightly-1)\n    (no output yet",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if code, out, _ := runCmd(d, "runs", "web", "--limit", "3", "--json"); code != 0 || !strings.Contains(out, `"result": "Failed"`) || !strings.Contains(out, `"started": "2026-12-29T02:00:00Z"`) {
		t.Errorf("--json: %d %s", code, out)
	}
	for _, args := range [][]string{{"runs"}, {"runs", "web", "--limit", "51"}} {
		if code, _, _ := runCmd(d, args...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	if code, _, errOut := runCmd(d, "runs", "none", "--limit", "3"); code != 1 || !strings.Contains(errOut, "app none not found") {
		t.Errorf("no app: %d %q", code, errOut)
	}
	if code, _, errOut := runCmd(runsDeps(t, ""), "runs", "web"); code != 1 || !strings.Contains(errOut, "newer shipelle server") {
		t.Errorf("older server: %d %q", code, errOut)
	}
	if code, out, _ := runCmd(runsDeps(t, `{"schedules":[],"runs":[]}`), "runs", "web", "--limit", "3"); code != 0 || !strings.Contains(out, "app web has no schedule in env") {
		t.Errorf("no schedule: %d %q", code, out)
	}
}

func TestConfigShowsAndRefusesSchedules(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.toml")
	write := func(when string) {
		t.Helper()
		text := "version = 1\nname = \"web\"\nimage = \"web\"\nport = 80\nhealth = \"/\"\n[[schedules]]\nname = \"nightly\"\nschedule = \"" + when + "\"\ncommand = [\"/app\", \"clean up\"]\n"
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("0 2 * * *")
	if code, out, errOut := runCmd(runsDeps(t, ""), "config", "--config", file); code != 0 || !strings.Contains(out, `schedule  nightly: 0 2 * * * (UTC): /app "clean up"`) {
		t.Fatalf("config: %d %q %q", code, out, errOut)
	}
	write("0 25 * * *")
	code, out, errOut := runCmd(runsDeps(t, ""), "config", "--config", file)
	if code != 1 || out != "" || !strings.Contains(errOut, `schedules: nightly: schedule "0 25 * * *" cannot be read: hour 25 is not between 0 and 23`) {
		t.Fatalf("config of a schedule that cannot be read: %d %q %q", code, out, errOut)
	}
}
