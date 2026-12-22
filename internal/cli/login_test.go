package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/clerkfake"
)

func newClerk(t *testing.T) *clerkfake.Server {
	return clerkfake.New(t)
}

type opened struct{ urls []string }

func (o *opened) open(url string) error {
	o.urls = append(o.urls, url)
	return errors.New("no browser here")
}

func loginDeps(t *testing.T, w *clerkfake.Server, terminal bool) (deps, string, *opened) {
	dir := t.TempDir()
	vars := map[string]string{"SHIPELLE_SERVER_URL": "https://shipelle.example.com", "SHIPELLE_CLERK_ISSUER": w.Issuer(), "SHIPELLE_CLERK_CLIENT_ID": clerkfake.ClientID}
	o := &opened{}
	return deps{
		getenv:      func(k string) string { return vars[k] },
		configDir:   func() (string, error) { return dir, nil },
		wait:        func(context.Context, time.Duration) bool { return true },
		isTerminal:  func(io.Writer) bool { return terminal },
		openBrowser: o.open,
	}, auth.CredentialsPath(dir), o
}

func runCLI(d deps, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(d, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func checkMode0600(t *testing.T, path string) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("no credentials file: %v", err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestLoginJSON(t *testing.T) {
	w := newClerk(t)
	w.Device = []string{"authorization_pending", "slow_down", "success"}
	d, path, o := loginDeps(t, w, true)
	code, out, errOut := runCLI(d, "login", "--json")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("output %q", out)
	}
	var first map[string]any
	if json.Unmarshal([]byte(lines[0]), &first) != nil || len(first) != 3 || first["user_code"] != clerkfake.UserCode || first["expires_in"] != float64(300) || first["verification_uri_complete"] != w.Issuer()+"/device?user_code="+clerkfake.UserCode {
		t.Fatalf("first line %q", lines[0])
	}
	var result map[string]string
	if json.Unmarshal([]byte(lines[1]), &result) != nil || result["email"] != clerkfake.Email || result["credentials"] != path {
		t.Fatalf("result line %q", lines[1])
	}
	if strings.Contains(out, w.Issued[0]) || strings.Contains(out, w.RefreshToken()) {
		t.Fatalf("a token reached the output: %q", out)
	}
	if len(o.urls) != 0 {
		t.Fatalf("--json opened a browser: %v", o.urls)
	}
	checkMode0600(t, path)
	c, err := auth.LoadCredentials(path, d.serverOverride())
	if err != nil || c.AccessToken != w.Issued[0] || c.RefreshToken != w.RefreshToken() || c.Email != clerkfake.Email {
		t.Fatalf("stored %+v %v", c, err)
	}
}

func TestLoginText(t *testing.T) {
	w := newClerk(t)
	d, path, o := loginDeps(t, w, true)
	code, out, errOut := runCLI(d, "login")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	url := w.Issuer() + "/device?user_code=" + clerkfake.UserCode
	for _, want := range []string{url, clerkfake.UserCode, "Signed in as dev@example.com", path} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q: %q", want, out)
		}
	}
	if len(o.urls) != 1 || o.urls[0] != url {
		t.Fatalf("browser opened %v", o.urls)
	}
	checkMode0600(t, path)
}

func TestLoginNoTerminalNoBrowser(t *testing.T) {
	w := newClerk(t)
	d, _, o := loginDeps(t, w, false)
	if code, _, errOut := runCLI(d, "login"); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if len(o.urls) != 0 {
		t.Fatalf("browser opened without a terminal: %v", o.urls)
	}
}

func TestLoginDenied(t *testing.T) {
	for _, outcome := range []string{"access_denied", "expired_token"} {
		w := newClerk(t)
		w.Device = []string{"authorization_pending", outcome}
		d, path, _ := loginDeps(t, w, false)
		code, _, errOut := runCLI(d, "login", "--json")
		if code != 1 || !(strings.Contains(errOut, "denied") || strings.Contains(errOut, "expired")) {
			t.Fatalf("%s: code %d, stderr %q", outcome, code, errOut)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: credentials written: %v", outcome, err)
		}
	}
}

func TestLoginUsage(t *testing.T) {
	w := newClerk(t)
	d, _, _ := loginDeps(t, w, false)
	if code, _, _ := runCLI(d, "login", "--tenant", "x"); code != 2 {
		t.Fatalf("code %d", code)
	}
	d.getenv = func(string) string { return "" }
	if code, _, errOut := runCLI(d, "login", "--env", "prd"); code != 2 || !strings.Contains(errOut, `no environment "prd"`) || !strings.Contains(errOut, "shipelle env add") {
		t.Fatalf("prd: %d %q", code, errOut)
	}
	if len(w.Calls) != 0 {
		t.Fatalf("Clerk called: %v", w.Paths())
	}
}

func TestLogoutRemovesCredentials(t *testing.T) {
	w := newClerk(t)
	d, path, _ := loginDeps(t, w, false)
	if code, _, errOut := runCLI(d, "login"); code != 0 {
		t.Fatalf("login: %d %q", code, errOut)
	}
	refresh := w.RefreshToken()
	code, out, _ := runCLI(d, "logout")
	if code != 0 || !strings.Contains(out, "Signed out") {
		t.Fatalf("logout: %d %q", code, out)
	}
	if got := w.RevokedTokens(); len(got) != 1 || got[0] != refresh {
		t.Fatalf("logout revoked %v, want the stored refresh token", got)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credentials still there: %v", err)
	}
	code, out, _ = runCLI(d, "logout", "--json")
	if code != 0 || !strings.Contains(out, `"removed": false`) {
		t.Fatalf("second logout: %d %q", code, out)
	}
}

func serverDeps(t *testing.T, w *clerkfake.Server, f *fakeServer) (deps, string) {
	dir := t.TempDir()
	if f.env == nil {
		f.env = map[string]string{}
	}
	f.env["SHIPELLE_CLERK_ISSUER"] = w.Issuer()
	f.env["SHIPELLE_CLERK_CLIENT_ID"] = clerkfake.ClientID
	d := f.deps("")
	d.serverTokens = nil
	d.configDir = func() (string, error) { return dir, nil }
	return d, auth.CredentialsPath(dir)
}

func storeExpired(t *testing.T, w *clerkfake.Server, path, server string) string {
	w.SetRefreshToken("refresh-old")
	old := w.Token(clerkfake.Email, time.Now().Add(-time.Minute), 0)
	if err := auth.SaveCredentials(path, server, auth.Credentials{AccessToken: old, RefreshToken: "refresh-old"}); err != nil {
		t.Fatal(err)
	}
	return old
}

func TestServerCallRefreshesExpiredToken(t *testing.T) {
	w := newClerk(t)
	f := newFakeServer(t)
	d, path := serverDeps(t, w, f)
	old := storeExpired(t, w, path, d.serverOverride())
	code, out, errOut := runSecrets(d, "list", "web")
	if code != 0 || !strings.Contains(out, "EXISTING") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
	if len(w.Issued) != 1 || len(f.tokens) != 1 || f.tokens[0] != "Bearer "+w.Issued[0] || f.tokens[0] == "Bearer "+old {
		t.Fatalf("server saw %v, issued %v", f.tokens, w.Issued)
	}
	c, _ := auth.LoadCredentials(path, d.serverOverride())
	if c.RefreshToken != w.RefreshToken() || c.RefreshToken == "refresh-old" || c.AccessToken != w.Issued[0] {
		t.Fatalf("stored %+v", c)
	}
	checkMode0600(t, path)
}

func TestServerCallRefusedRefreshSaysLogin(t *testing.T) {
	w := newClerk(t)
	w.Refresh = []string{"invalid_grant"}
	f := newFakeServer(t)
	d, path := serverDeps(t, w, f)
	storeExpired(t, w, path, d.serverOverride())
	code, _, errOut := runSecrets(d, "list", "web")
	if code != 1 || !strings.Contains(errOut, "run `shipelle login`") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if len(f.requests) != 0 {
		t.Fatalf("shipelle server called: %v", f.requests)
	}
}

func TestServerCallSignedOut(t *testing.T) {
	w := newClerk(t)
	f := newFakeServer(t)
	d, _ := serverDeps(t, w, f)
	code, _, errOut := runSecrets(d, "list", "web")
	if code != 1 || !strings.Contains(errOut, "run `shipelle login`") || len(f.requests) != 0 || len(w.Calls) != 0 {
		t.Fatalf("code %d, stderr %q, server %v, clerk %v", code, errOut, f.requests, w.Paths())
	}
}

func TestTokenSkipsStore(t *testing.T) {
	w := newClerk(t)
	f := newFakeServer(t)
	f.env = map[string]string{"SHIPELLE_TOKEN": "agent-token"}
	d, path := serverDeps(t, w, f)
	storeExpired(t, w, path, d.serverOverride())
	if code, _, errOut := runSecrets(d, "list", "web"); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if len(f.tokens) != 1 || f.tokens[0] != "Bearer agent-token" || len(w.Calls) != 0 {
		t.Fatalf("server saw %v, clerk %v", f.tokens, w.Paths())
	}
}

func TestLogoutRemovesEvenWhenRevokeFails(t *testing.T) {
	w := newClerk(t)
	d, path, _ := loginDeps(t, w, false)
	if code, _, errOut := runCLI(d, "login"); code != 0 {
		t.Fatalf("login: %d %q", code, errOut)
	}
	w.Close()
	code, out, errOut := runCLI(d, "logout", "--json")
	if code != 0 || !strings.Contains(out, `"removed": true`) || !strings.Contains(out, `"revoked": false`) || !strings.Contains(out, "revokeError") {
		t.Fatalf("logout: %d %q %q", code, out, errOut)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credentials still there: %v", err)
	}
}

func TestLoginAsksTheServerForClerk(t *testing.T) {
	w := newClerk(t)
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/config" || r.Header.Get("Authorization") != "" {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		asked++
		_, _ = rw.Write([]byte(`{"issuer":"` + w.Issuer() + `","clientId":"` + clerkfake.ClientID + `"}`))
	}))
	t.Cleanup(srv.Close)
	d, path, _ := loginDeps(t, w, false)
	vars := map[string]string{"SHIPELLE_SERVER_URL": srv.URL}
	d.getenv = func(k string) string { return vars[k] }
	if code, _, errOut := runCLI(d, "login"); code != 0 || asked != 1 {
		t.Fatalf("login: %d %q asked %d", code, errOut, asked)
	}
	c, err := auth.LoadCredentials(path, d.serverOverride())
	if err != nil || c.Issuer != w.Issuer() || c.ClientID != clerkfake.ClientID {
		t.Fatalf("stored %+v %v", c, err)
	}
	w.SetRefreshToken(c.RefreshToken)
	c.AccessToken = w.Token(clerkfake.Email, time.Now().Add(-time.Minute), 9)
	_ = auth.SaveCredentials(path, d.serverOverride(), c)
	ts, err := d.tokenSource(environment{server: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := ts.Token(context.Background()); err != nil || tok == c.AccessToken {
		t.Fatalf("refresh with the stored issuer: %v", err)
	}
	if asked != 1 {
		t.Fatalf("refresh asked the shipelle server again: %d", asked)
	}
}

func TestLoginServerWithoutClerk(t *testing.T) {
	w := newClerk(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusServiceUnavailable)
		_, _ = rw.Write([]byte(`{"error":"this shipelle server has no Clerk issuer (SHIPELLE_SERVER_CLERK_ISSUER)"}`))
	}))
	t.Cleanup(srv.Close)
	d, _, _ := loginDeps(t, w, false)
	vars := map[string]string{"SHIPELLE_SERVER_URL": srv.URL}
	d.getenv = func(k string) string { return vars[k] }
	if code, _, errOut := runCLI(d, "login"); code != 1 || !strings.Contains(errOut, "SHIPELLE_SERVER_CLERK_ISSUER") || len(w.Calls) != 0 {
		t.Fatalf("login: %d %q", code, errOut)
	}
}
