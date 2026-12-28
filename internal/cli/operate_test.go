package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

func operateServer(t *testing.T, status int, body string) deps {
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusConflict {
			w.Header().Set("Retry-After", "30")
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"SHIPELLE_SERVER_URL": srv.URL}
	return deps{
		http:   srv.Client(),
		getenv: func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) {
			return auth.Static("server-token"), nil
		},
	}
}

func TestScaleOutcomes(t *testing.T) {
	code, out, _ := runCmd(operateServer(t, 200, `{"app":"web","min":1,"max":1,"state":"done"}`), "scale", "web", "--min", "1", "--max", "1")
	if code != 0 || out != "scaled to 1-1: web\n" {
		t.Fatalf("done: %d %q", code, out)
	}
	code, out, _ = runCmd(operateServer(t, 200, `{"app":"web","min":1,"max":1,"state":"accepted"}`), "scale", "web", "--min", "1", "--max", "1")
	if code != 0 || !strings.Contains(out, "scaled to 1-1: web (accepted: still in progress in Azure; shipelle status web shows when it finishes)") {
		t.Fatalf("accepted: %d %q", code, out)
	}
	code, out, errOut := runCmd(operateServer(t, 502, `{"error":"Azure failed to scale web: ContainerAppInvalidScale: min 1 is refused"}`), "scale", "web", "--min", "1", "--max", "1")
	if code != 1 || out != "" || !strings.Contains(errOut, "shipelle: shipelle server: Azure failed to scale web: ContainerAppInvalidScale: min 1 is refused") {
		t.Fatalf("failed: %d %q %q", code, out, errOut)
	}
	code, _, errOut = runCmd(operateServer(t, 409, `{"error":"Azure is still applying an earlier change to web; try again in 30s (shipelle status web shows its provisioning)","code":"operation_in_progress"}`), "scale", "web", "--min", "1", "--max", "1")
	if code != 1 || !strings.Contains(errOut, "Azure is still applying an earlier change to web; try again in 30s") {
		t.Fatalf("busy: %d %q", code, errOut)
	}
}

func TestRestartRecovered(t *testing.T) {
	code, out, _ := runCmd(operateServer(t, 200, `{"app":"web","restarted":["web--r2"],"recovered":true}`), "restart", "web")
	if code != 0 || out != "restarted web (its failed provisioning was cleared first by re-applying its scale)\n" {
		t.Fatalf("recovered: %d %q", code, out)
	}
	code, out, _ = runCmd(operateServer(t, 200, `{"app":"web","restarted":["web--r2"],"recovered":false}`), "restart", "web")
	if code != 0 || out != "restarted web\n" {
		t.Fatalf("plain: %d %q", code, out)
	}
}

type noDeadline struct {
	t    *testing.T
	next http.RoundTripper
}

func (n noDeadline) RoundTrip(r *http.Request) (*http.Response, error) {
	if _, ok := r.Context().Deadline(); ok && r.Method == http.MethodPost {
		n.t.Errorf("%s %s gives up before the server answers", r.Method, r.URL.Path)
	}
	return n.next.RoundTrip(r)
}

func TestScaleAndCreateWaitForTheServer(t *testing.T) {
	for _, args := range [][]string{{"scale", "web", "--min", "1", "--max", "1"}, {"apps", "create", "web"}} {
		d := operateServer(t, 200, `{"app":"web","state":"done"}`)
		d.http = &http.Client{Transport: noDeadline{t, d.http.Transport}}
		if code, _, errOut := runCmd(d, args...); code != 0 {
			t.Errorf("%v: %d %s", args, code, errOut)
		}
	}
}

func TestDestroyOfAnAppThatIsNotFound(t *testing.T) {
	d := operateServer(t, 404, `{"error":"app web not found in env dev"}`)
	for _, args := range [][]string{{"destroy", "web", "--confirm", "web"}, {"destroy", "web", "--confirm", "web", "--json"}} {
		code, out, errOut := runCmd(d, args...)
		if code != 1 || out != "" || !strings.Contains(errOut, "app web not found in env") {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
}
