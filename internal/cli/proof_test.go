package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const theProof = "eyJ.proof.signature"

func proofServer(t *testing.T, env map[string]string) (deps, *[]string) {
	t.Helper()
	seen := &[]string{}
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		*seen = append(*seen, strings.TrimSpace(strings.Join([]string{r.Method, r.URL.Path, b["for"], b["digest"], r.Header.Get("Authorization")}, " ")))
		switch r.URL.Path {
		case "/v1/apps/hello/proof":
			_ = json.NewEncoder(w).Encode(map[string]string{"env": "dev", "for": b["for"], "app": "hello", "digest": "sha256:aa", "revision": "hello--r2", "made": "2027-01-02T00:00:00Z", "ends": "2027-01-03T00:00:00Z", "proof": theProof})
		case "/v1/apps/sick/proof":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"no health proof for sick: it is stopped"}`))
		case "/v1/proof-key":
			_, _ = w.Write([]byte(`{"env":"dev","publicKey":"old-public"}`))
		case "/v1/proof-key/replace":
			_, _ = w.Write([]byte(`{"env":"dev","publicKey":"new-public"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	env["SHIPELLE_SERVER_URL"] = srv.URL
	return httptestDeps(srv, env), seen
}

func httptestDeps(srv *httptest.Server, env map[string]string) deps {
	return deps{stdin: strings.NewReader(""), http: srv.Client(), getenv: func(k string) string { return env[k] },
		configDir: func() (string, error) { return "/nonexistent-dev-config", nil }}
}

func TestProveWritesOnlyTheProofToStdout(t *testing.T) {
	d, seen := proofServer(t, map[string]string{"SHIPELLE_API_TOKEN": "shipelledt_0123456789abcdef_SECRET"})
	code, out, errOut := runCmd(d, "prove", "hello", "prod", "--digest", "sha256:aa")
	if code != 0 || out != theProof+"\n" || !strings.Contains(errOut, "for env prod, until 2027-01-03T00:00:00Z") || strings.Contains(errOut, theProof) {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if got := strings.Join(*seen, ","); got != "POST /v1/apps/hello/proof prod sha256:aa Bearer shipelledt_0123456789abcdef_SECRET" {
		t.Fatalf("calls: %s", got)
	}
	code, out, errOut = runCmd(d, "prove", "hello", "prod", "--json")
	var got map[string]string
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got["proof"] != theProof || got["for"] != "prod" || got["digest"] != "sha256:aa" || errOut != "" {
		t.Fatalf("--json: %d %q %q", code, out, errOut)
	}
	for app, want := range map[string]string{"sick": "it is stopped", "ghost": "has no such app"} {
		if code, out, errOut := runCmd(d, "prove", app, "prod"); code != 1 || out != "" || !strings.Contains(errOut, want) {
			t.Errorf("%s: %d %q %q", app, code, out, errOut)
		}
	}
	for _, bad := range [][]string{{"prove"}, {"prove", "hello"}, {"prove", "Bad", "prod"}, {"prove", "hello", "prod", "more"}} {
		if code, _, _ := runCmd(d, bad...); code != 2 {
			t.Errorf("%v: %d", bad, code)
		}
	}
}

func TestProofKeyShowsAndReplacesThePublicKey(t *testing.T) {
	d, seen := proofServer(t, map[string]string{"SHIPELLE_TOKEN": "person-token"})
	for want, args := range map[string][]string{"old-public": {"proof-key"}, "new-public": {"proof-key", "replace"}} {
		if code, out, errOut := runCmd(d, args...); code != 0 || out != want+"\n" {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
		if code, out, _ := runCmd(d, append(args, "--json")...); code != 0 || !strings.Contains(out, `"publicKey": "`+want+`"`) {
			t.Errorf("%v --json: %d %q", args, code, out)
		}
	}
	all := strings.Join(*seen, ",")
	if strings.Count(all, "GET /v1/proof-key ") != 2 || strings.Count(all, "POST /v1/proof-key/replace ") != 2 {
		t.Errorf("calls: %s", all)
	}
	if code, _, _ := runCmd(d, "proof-key", "show"); code != 2 {
		t.Errorf("an unknown subcommand: %d", code)
	}
}

func TestHelpSaysThatGuardedEnvironmentsAreNotFinished(t *testing.T) {
	for _, name := range []string{"deploy", "server", "prove", "proof-key", "requests"} {
		if code, out, _ := runCmd(deps{}, "help", name); code != 0 || !strings.Contains(out, "Guarded environments are not finished") {
			t.Errorf("shipelle help %s does not say it: %d", name, code)
		}
	}
}
