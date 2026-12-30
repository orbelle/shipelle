package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/cryptotest"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/buildinfo"
	"github.com/orbelle/shipelle/internal/dashback"
	"github.com/orbelle/shipelle/internal/front"
	"github.com/orbelle/shipelle/internal/loganalytics"

	"github.com/golang-jwt/jwt/v5"
)

const (
	sessionCookie = "shipelle_session"
	stateCookie   = "shipelle_signin_state"
	publicURL     = "https://shipelle.example.com"
	fakeAPIKey    = "sk_test_fake_key"
	clientID      = "client_test"
)

type fakeClerkWeb struct {
	mu        sync.Mutex
	is        *issuer
	secrets   []string
	codes     []string
	verifiers []string
	logouts   []string
	refreshes []string
	live      map[string]string
	issued    int
	ttl       time.Duration
	refuse    bool
	refreshAs string
}

func fakeToken(sid string, exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	payload, _ := json.Marshal(map[string]any{"sid": sid, "exp": exp.Unix()})
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(payload) + ".sig"
}

var dashUsers = map[string]map[string]any{
	"dev":         {"sub": "user_dev", "email": "Dev@Example.com", "email_verified": true},
	"unverified":  {"sub": "user_u", "email": "new@example.com", "email_verified": false},
	"no-email":    {"sub": "user_n", "email": "", "email_verified": true},
	"impersonate": {"sub": "user_dev", "email": "dev@example.com", "email_verified": true, "act": map[string]string{"sub": "user_admin"}},
	"outsider":    {"sub": "user_o", "email": "someone@outside.example", "email_verified": true},
	"lookalike":   {"sub": "user_l", "email": "dev@example.com.evil.com", "email_verified": true},
	"subdomain":   {"sub": "user_s", "email": "dev@sub.example.com", "email_verified": true},
}

func newFakeClerkWeb(t *testing.T) *fakeClerkWeb {
	f := &fakeClerkWeb{is: newIssuer(t), live: map[string]string{}, ttl: 5 * time.Minute}
	f.is.extra = f.serve
	return f
}

func (f *fakeClerkWeb) client() *http.Client { return f.is.srv.Client() }

func (f *fakeClerkWeb) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	refuse := func(status int, code string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"` + code + `"}`))
	}
	_ = r.ParseForm()
	form := r.PostForm
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
		f.secrets = append(f.secrets, form.Get("client_secret"))
		if form.Get("client_secret") != fakeAPIKey || form.Get("client_id") != testWebClient {
			refuse(http.StatusUnauthorized, "invalid_client")
			return
		}
		code := form.Get("code")
		switch form.Get("grant_type") {
		case "authorization_code":
			f.codes = append(f.codes, code)
			f.verifiers = append(f.verifiers, form.Get("code_verifier"))
			if form.Get("code_verifier") == "" || form.Get("redirect_uri") != publicURL+"/" {
				refuse(http.StatusBadRequest, "invalid_grant")
				return
			}
		case "refresh_token":
			f.refreshes = append(f.refreshes, form.Get("refresh_token"))
			var ok bool
			code, ok = f.live[form.Get("refresh_token")]
			delete(f.live, form.Get("refresh_token"))
			if !ok || f.refuse {
				refuse(http.StatusBadRequest, "invalid_grant")
				return
			}
			if f.refreshAs != "" {
				code = f.refreshAs
			}
		default:
			refuse(http.StatusBadRequest, "unsupported_grant_type")
			return
		}
		u, ok := dashUsers[code]
		if !ok {
			refuse(http.StatusBadRequest, "invalid_grant")
			return
		}
		f.issued++
		rt := "rt_" + itoa(f.issued)
		f.live[rt] = code
		c := jwt.MapClaims{"iss": testIssuer, "client_id": testWebClient, "sid": "session_" + code, "exp": time.Now().Add(f.ttl).Unix(), "iat": time.Now().Unix(), "jti": rt}
		for k, v := range u {
			c[k] = v
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": f.is.sign("k1", c), "refresh_token": rt, "expires_in": int(f.ttl.Seconds()), "token_type": "Bearer"})
	case r.Method == http.MethodPost && r.URL.Path == "/oauth/token/revoke":
		if form.Get("client_secret") != fakeAPIKey || form.Get("client_id") != testWebClient {
			refuse(http.StatusUnauthorized, "invalid_client")
			return
		}
		f.logouts = append(f.logouts, form.Get("token"))
		delete(f.live, form.Get("token"))
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeClerkWeb) exchanges() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.codes)
}

type dashEnv struct {
	srv     *httptest.Server
	ak      *fakeClerkWeb
	az      *azfake.Server
	fv      *fakeVault
	ui      UI
	logs    *lockedBuffer
	plain   *http.Client
	cfg     Config
	vault   Vault
	server  *Server
	backend *Backend
	store   *dashback.Memory
}

func (e *dashEnv) collect(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		id, started := e.backend.Collector.Refresh("test")
		e.backend.Collector.Wait(ctx, id)
		if started && ctx.Err() == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the collect did not finish")
}

func (e *dashEnv) restart(t *testing.T) {
	t.Helper()
	ui, err := LoadUI(context.Background(), e.cfg, e.vault, e.ak.client(), NewAuthenticator(e.cfg, e.ak.client()))
	if err != nil {
		t.Fatal(err)
	}
	ui.Front.Backend = e.server.UI.Front.Backend
	next := *e.server
	next.UI = ui
	srv := httptest.NewServer(next.Handler())
	t.Cleanup(srv.Close)
	e.srv, e.ui, e.server = srv, ui, &next
}

func dashConfig(ak *fakeClerkWeb) Config {
	return Config{Env: "dev", PublicURL: publicURL, ClerkIssuer: testIssuer, ClerkCLIClientID: testCLIClient, ClerkDashboardClientID: testWebClient,
		Domain: "example.com", ClerkSecretName: DefaultClerkSecretName, Self: "shipelle", Subscription: "11111111-2222-3333-4444-555555555555", ResourceGroup: "dev-rg"}
}

func newDashboard(t *testing.T, mods ...func(*Server)) *dashEnv {
	ak := newFakeClerkWeb(t)
	az := azfake.New(t)
	azfake.Dev(az)
	apps := azfake.GroupPath + "/providers/Microsoft.App/containerApps/web"
	for _, p := range []string{"/stop", "/start", "/revisions/web--r1/restart", "/revisions/web--r2/restart"} {
		az.ARM[apps+p] = "{}"
	}
	az.Logs = func(string) (int, string) {
		return 200, azfake.Rows([]any{"2026-11-22T06:00:02Z", "web--r2", "stdout", "web listening on :8080\n"})
	}
	fv := newFakeVault(t)
	fv.secrets["shipelle--clerk-client-secret"] = fakeAPIKey
	fv.secrets["web--db-password"] = "s3cret-value"
	vault := Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client()}
	cfg := dashConfig(ak)
	ui, err := LoadUI(context.Background(), cfg, vault, ak.client(), NewAuthenticator(cfg, ak.client()))
	if err != nil {
		t.Fatal(err)
	}
	dist := t.TempDir()
	sums := "aaaa1111  dev-linux-amd64\nbbbb2222  dev-darwin-arm64\n"
	for name, body := range map[string]string{"SHA256SUMS": sums, "dev-linux-amd64": "bin", "dev-darwin-arm64": "bin", "install.sh": "#!/bin/sh\n"} {
		if err := os.WriteFile(filepath.Join(dist, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	logs := &lockedBuffer{}
	s := &Server{
		Env:     "dev",
		Version: "v0.1.40",
		Dist:    dist,
		Auth:    NewAuthenticator(Config{}, nil),
		Vault:   vault,
		ARM:     arm.Client{BaseURL: az.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: az.Client()},
		Logs:    loganalytics.Client{BaseURL: az.URL, Tokens: staticTokens("logs-tok"), HTTP: az.Client()},
		UI:      ui,
		Log:     slog.New(slog.NewJSONHandler(logs, nil)),
	}
	for _, mod := range mods {
		mod(s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	bcfg := cfg
	bcfg.BackendAddr, bcfg.RefreshGap, bcfg.CollectEvery = "127.0.0.1:0", 20*time.Millisecond, time.Hour
	store := &dashback.Memory{}
	backend, err := s.StartBackend(ctx, bcfg, store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(backend.Close)
	ui.Front.Backend = backend.Client
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	e := &dashEnv{srv: srv, ak: ak, az: az, fv: fv, ui: ui, logs: logs, plain: plain, cfg: cfg, vault: vault, server: s, backend: backend, store: store}
	e.collect(t)
	return e
}

type reply struct {
	code    int
	body    string
	header  http.Header
	cookies map[string]*http.Cookie
}

func (e *dashEnv) do(t *testing.T, method, path string, cookies []*http.Cookie, form url.Values, origin string) reply {
	t.Helper()
	h := http.Header{}
	if origin != "" {
		h.Set("Origin", origin)
	}
	return e.doHeaders(t, method, path, cookies, form, h)
}

func (e *dashEnv) doHeaders(t *testing.T, method, path string, cookies []*http.Cookie, form url.Values, h http.Header) reply {
	t.Helper()
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range h {
		req.Header[k] = v
	}
	for _, c := range cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	resp, err := e.plain.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	out := reply{code: resp.StatusCode, body: string(b), header: resp.Header, cookies: map[string]*http.Cookie{}}
	for _, c := range resp.Cookies() {
		out.cookies[c.Name] = c
	}
	return out
}

func strictCookie(t *testing.T, c *http.Cookie) {
	t.Helper()
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie is not HttpOnly, Secure and SameSite=Lax: %+v", c)
	}
}

func (e *dashEnv) startSignIn(t *testing.T) (*http.Cookie, url.Values) {
	t.Helper()
	r := e.do(t, "GET", "/login", nil, nil, "")
	if r.code != http.StatusFound {
		t.Fatalf("login: %d", r.code)
	}
	loc, err := url.Parse(r.header.Get("Location"))
	if err != nil || !strings.HasPrefix(loc.String(), testIssuer+"/oauth/authorize?") {
		t.Fatalf("login goes to %s", r.header.Get("Location"))
	}
	state := r.cookies[stateCookie]
	strictCookie(t, state)
	return state, loc.Query()
}

func (e *dashEnv) signIn(t *testing.T, code string) (reply, *http.Cookie) {
	t.Helper()
	e.collect(t)
	state, q := e.startSignIn(t)
	r := e.do(t, "GET", "/?code="+code+"&state="+url.QueryEscape(q.Get("state")), []*http.Cookie{state}, nil, "")
	return r, r.cookies[sessionCookie]
}

func (e *dashEnv) session(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	r, c := e.signIn(t, "dev")
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/" || c == nil {
		t.Fatalf("dev sign-in: %d %s", r.code, r.body)
	}
	home := e.do(t, "GET", "/", []*http.Cookie{c}, nil, "")
	i := strings.Index(home.body, `name="csrf" value="`)
	if i < 0 {
		t.Fatalf("no csrf token on the page: %s", home.body)
	}
	rest := home.body[i+len(`name="csrf" value="`):]
	return c, rest[:strings.Index(rest, `"`)]
}

func (e *dashEnv) armWrites() []string {
	var out []string
	for _, r := range e.az.Seen() {
		if r.Method != http.MethodGet && !strings.HasPrefix(r.Path, "/v1/workspaces/") {
			out = append(out, r.Method+" "+strings.TrimPrefix(r.Path, azfake.GroupPath+"/providers/Microsoft.App/containerApps/"))
		}
	}
	return out
}

func TestDashboardOff(t *testing.T) {
	t.Parallel()
	e, _ := newReadAPI(t, UI{})
	for _, p := range []string{"/", "/landing", "/login", "/signed-out", "/apps/web", "/static/site.css", "/app.js", "/config.json"} {
		if resp, _ := get(t, e.srv.URL+p); resp.StatusCode != 404 {
			t.Errorf("%s with no UI: %d", p, resp.StatusCode)
		}
	}
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	return getWith(t, url, nil)
}

func getWith(t *testing.T, url string, h http.Header) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range h {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func devSession(s *front.Sessions, c *http.Cookie) error {
	if c == nil {
		return errors.New("no session cookie")
	}
	got, ok := peek(s, c.Value)
	if !ok {
		return fmt.Errorf("the session cookie is not a sealed session: %q", c.Value)
	}
	want := front.Session{Email: "dev@example.com", UserID: "user_dev", SID: "session_dev", Refresh: "rt_1", CSRF: got.CSRF, Expires: got.Expires}
	if got != want {
		return fmt.Errorf("the session cookie holds %+v, want %+v", got, want)
	}
	if csrf, err := base64.RawURLEncoding.DecodeString(got.CSRF); err != nil || len(csrf) != 32 {
		return fmt.Errorf("the CSRF token is not 32 random bytes: %q", got.CSRF)
	}
	return nil
}

func TestDevSession(t *testing.T) {
	cryptotest.SetGlobalRandom(t, 1)
	s := testSessions(t, fakeAPIKey)
	id := Identity{UserID: "user_dev", Email: "dev@example.com", SessionID: "session_dev", RefreshToken: "rt_1", Expires: time.Now()}
	seal := func(id Identity) *http.Cookie {
		c, err := sealed(t, s, id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	good := seal(id)
	for !strings.Contains(good.Value, "dev") {
		good = seal(id)
	}
	if err := devSession(s, good); err != nil {
		t.Errorf("a sealed session whose value happens to hold the code was refused: %v", err)
	}
	inside := id
	inside.SessionID = "dev"
	for name, c := range map[string]*http.Cookie{
		"no cookie":              nil,
		"empty value":            {Name: sessionCookie},
		"the code alone":         {Name: sessionCookie, Value: "dev"},
		"the code before":        {Name: sessionCookie, Value: "dev." + good.Value},
		"the code after":         {Name: sessionCookie, Value: good.Value + "dev"},
		"the code in the sealed": seal(inside),
	} {
		if devSession(s, c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDashboardSignIn(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	r := e.do(t, "GET", "/", nil, nil, "")
	if r.code != 200 || !strings.Contains(r.body, `href="/login"`) || !strings.Contains(r.body, "Sign in with your @example.com account") || strings.Count(r.body, "<script") != 1 || !strings.Contains(r.body, `<script src="/static/theme.js"></script>`) {
		t.Fatalf("signed-out home: %d %s", r.code, r.body)
	}
	state, q := e.startSignIn(t)
	saved, verifier, _ := strings.Cut(state.Value, ".")
	want := map[string]string{"client_id": testWebClient, "redirect_uri": publicURL + "/", "response_type": "code", "prompt": "login", "state": saved,
		"scope": "openid profile email offline_access", "code_challenge_method": "S256", "code_challenge": pkceChallenge(verifier)}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("authorize %s = %q, want %q", k, q.Get(k), v)
		}
	}
	if len(saved) < 32 || len(verifier) < 43 {
		t.Fatalf("state or verifier too short: %q", state.Value)
	}
	r = e.do(t, "GET", "/?code=dev&state="+url.QueryEscape(saved), []*http.Cookie{state}, nil, "")
	c := r.cookies[sessionCookie]
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/" {
		t.Fatalf("callback: %d %s", r.code, r.body)
	}
	strictCookie(t, c)
	if c.Path != "/" || c.MaxAge <= 0 {
		t.Fatalf("session cookie: %+v", c)
	}
	if err := devSession(e.ui.Front.Sessions, c); err != nil {
		t.Fatal(err)
	}
	if cleared := r.cookies[stateCookie]; cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("state cookie not cleared: %+v", cleared)
	}
	if e.ak.secrets[0] != fakeAPIKey || e.ak.verifiers[0] != verifier {
		t.Fatalf("the code exchange sent secret %q and verifier %q, not the vault's secret and the state's verifier", e.ak.secrets[0], e.ak.verifiers[0])
	}
	home := e.do(t, "GET", "/?f=", []*http.Cookie{c}, nil, "")
	for _, s := range []string{"dev@example.com", `href="/apps/web"`, `href="/apps/api"`, "https://web.dev.example.com", `action="/logout"`, `<a class="tag tag-access-public" href="/?f=access%3Apublic" title="Filter by access:public" data-testid="tag">access:public</a>`, `<a class="tag tag-access-internal" href="/?f=access%3Ainternal" title="Filter by access:internal" data-testid="tag">access:internal</a>`} {
		if !strings.Contains(home.body, s) {
			t.Errorf("apps page lacks %s", s)
		}
	}
	if strings.Count(home.body, "<script") != 2 || !strings.Contains(home.body, `<script src="/static/theme.js"></script>`) || !strings.Contains(home.body, `<script src="/static/live.js" defer></script>`) {
		t.Fatal("apps page has a script other than /static/theme.js and /static/live.js")
	}
	if !strings.Contains(e.logs.String(), `"msg":"dashboard.signin","caller":"dev@example.com"`) {
		t.Fatalf("sign-in not logged: %s", e.logs.String())
	}
	if strings.Contains(e.logs.String(), fakeAPIKey) || strings.Contains(home.body, fakeAPIKey) {
		t.Fatal("the client secret leaked")
	}
}

func TestDashboardStateChecked(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	state, q := e.startSignIn(t)
	cases := map[string]struct {
		path    string
		cookies []*http.Cookie
	}{
		"no state cookie": {"/?code=dev&state=" + url.QueryEscape(q.Get("state")), nil},
		"wrong state":     {"/?code=dev&state=forged", []*http.Cookie{state}},
		"no state":        {"/?code=dev", []*http.Cookie{state}},
		"forged cookie":   {"/?code=dev&state=forged", []*http.Cookie{{Name: stateCookie, Value: "other"}}},
		"no verifier":     {"/?code=dev&state=forged", []*http.Cookie{{Name: stateCookie, Value: "forged"}}},
	}
	for name, c := range cases {
		r := e.do(t, "GET", c.path, c.cookies, nil, "")
		if r.code != http.StatusBadRequest || r.cookies[sessionCookie] != nil || !strings.Contains(r.body, "Sign in again") {
			t.Errorf("%s: %d %v", name, r.code, r.cookies)
		}
	}
	if e.ak.exchanges() != 0 {
		t.Fatalf("a refused state reached Clerk: %d", e.ak.exchanges())
	}
}

func TestDashboardRefusals(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	cases := map[string]string{
		"unverified":  "Verify your email",
		"no-email":    "Verify your email",
		"impersonate": "impersonated sign-in is refused",
		"outsider":    "only for @example.com",
		"lookalike":   "only for @example.com",
		"subdomain":   "only for @example.com",
		"unknown":     "Sign-in failed",
	}
	for code, msg := range cases {
		r, c := e.signIn(t, code)
		want := http.StatusForbidden
		if code == "unknown" {
			want = http.StatusBadGateway
		}
		if r.code != want || c != nil || !strings.Contains(r.body, msg) {
			t.Errorf("%s: %d %v %s", code, r.code, c, r.body)
		}
	}
}

func TestDashboardAppPageAndActions(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	if r := e.do(t, "GET", "/apps/web", nil, nil, ""); r.code != http.StatusSeeOther || r.header.Get("Location") != "/" {
		t.Fatalf("signed-out app page: %d", r.code)
	}
	c, csrf := e.session(t)
	page := e.do(t, "GET", "/apps/web?since=15m", []*http.Cookie{c}, nil, "")
	for _, s := range []string{"web--r1", "web--r2", "90%", "db-password", "<dt>Access</dt><dd>public</dd>",
		`<option value="15m" selected>`, `data-src="/apps/web/logs?since=15m&amp;part=1"`, `action="/apps/web/scale"`, `action="/apps/web/restart"`, `action="/apps/web/stop"`, `<dd data-testid="running">Running</dd>`,
		`action="/apps/web/destroy"`, `data-testid="destroy-confirm"`, "Type <strong>web</strong> to confirm", "its own secrets (1)", "its volumes with their data",
		`name="csrf" value="` + csrf + `"`} {
		if !strings.Contains(page.body, s) {
			t.Errorf("app page lacks %s", s)
		}
	}
	if strings.Contains(page.body, `action="/apps/web/start"`) {
		t.Error("a running app's page offers Start")
	}
	if page.code != 200 || strings.Count(page.body, "<script") != 2 || strings.Contains(page.body, "s3cret-value") || strings.Contains(page.body, "web listening on :8080") {
		t.Fatalf("app page: %d", page.code)
	}
	logs := e.do(t, "GET", "/apps/web/logs?since=15m&part=1", []*http.Cookie{c}, nil, "")
	if logs.code != 200 || !strings.Contains(logs.body, "web listening on :8080") || strings.Contains(logs.body, "<html") {
		t.Fatalf("logs fragment: %d %s", logs.code, logs.body)
	}
	if full := e.do(t, "GET", "/apps/web/logs?since=15m", []*http.Cookie{c}, nil, ""); full.code != 200 || !strings.Contains(full.body, "web listening on :8080") || !strings.Contains(full.body, `<option value="15m" selected>`) {
		t.Fatalf("logs page: %d %s", full.code, full.body)
	}
	jar := []*http.Cookie{c}
	refused := []struct {
		name, path string
		form       url.Values
		origin     string
		cookies    []*http.Cookie
		code       int
	}{
		{"no csrf", "/apps/web/stop", url.Values{"confirm": {"web"}}, "", jar, 403},
		{"wrong csrf", "/apps/web/stop", url.Values{"csrf": {"forged"}, "confirm": {"web"}}, "", jar, 403},
		{"foreign origin", "/apps/web/stop", url.Values{"csrf": {csrf}, "confirm": {"web"}}, "https://evil.example", jar, 403},
		{"signed out", "/apps/web/stop", url.Values{"csrf": {csrf}, "confirm": {"web"}}, "", nil, 401},
		{"unconfirmed stop", "/apps/web/stop", url.Values{"csrf": {csrf}}, "", jar, 400},
		{"unconfirmed restart", "/apps/web/restart", url.Values{"csrf": {csrf}, "confirm": {"api"}}, "", jar, 400},
		{"bad scale", "/apps/web/scale", url.Values{"csrf": {csrf}, "min": {"5"}, "max": {"2"}}, "", jar, 400},
		{"unknown action", "/apps/web/explode", url.Values{"csrf": {csrf}, "confirm": {"web"}}, "", jar, 404},
		{"bad app", "/apps/Web_1/start", url.Values{"csrf": {csrf}}, "", jar, 400},
	}
	for _, rc := range refused {
		if r := e.do(t, "POST", rc.path, rc.cookies, rc.form, rc.origin); r.code != rc.code {
			t.Errorf("%s: %d, want %d", rc.name, r.code, rc.code)
		}
	}
	if w := e.armWrites(); len(w) != 0 {
		t.Fatalf("refused actions reached ARM: %v", w)
	}
	done := []struct {
		path string
		form url.Values
	}{
		{"/apps/web/scale", url.Values{"csrf": {csrf}, "min": {"1"}, "max": {"3"}}},
		{"/apps/web/restart", url.Values{"csrf": {csrf}, "confirm": {"web"}}},
		{"/apps/web/stop", url.Values{"csrf": {csrf}, "confirm": {"web"}}},
		{"/apps/web/start", url.Values{"csrf": {csrf}}},
	}
	for _, d := range done {
		action := d.path[strings.LastIndex(d.path, "/")+1:]
		r := e.do(t, "POST", d.path, jar, d.form, publicURL)
		if r.code != http.StatusSeeOther || r.header.Get("Location") != "/apps/web?done="+action {
			t.Fatalf("%s: %d %s", d.path, r.code, r.body)
		}
	}
	want := []string{"PATCH web", "POST web/revisions/web--r1/restart", "POST web/revisions/web--r2/restart", "POST web/stop", "POST web/start"}
	if got := e.armWrites(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ARM writes: %v", got)
	}
	for _, a := range []string{"app.scale", "app.restart", "app.stop", "app.start"} {
		if !strings.Contains(e.logs.String(), `"msg":"`+a+`","caller":"dev@example.com","oid":"user_dev"`) {
			t.Errorf("%s not audited: %s", a, e.logs.String())
		}
	}
	notice := e.do(t, "GET", "/apps/web?done=stop", jar, nil, "")
	if !strings.Contains(notice.body, "Stop requested.") {
		t.Fatal("no notice after stop")
	}
}

func TestDashboardSignOut(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	if r := e.do(t, "POST", "/logout", []*http.Cookie{c}, url.Values{"csrf": {"forged"}}, ""); r.code != 403 {
		t.Fatalf("logout without the token: %d", r.code)
	}
	if !e.signedInWith(t, c) {
		t.Fatal("a forged logout ended the session")
	}
	r := e.do(t, "POST", "/logout", []*http.Cookie{c}, url.Values{"csrf": {csrf}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/signed-out" {
		t.Fatalf("logout: %d %s", r.code, r.header.Get("Location"))
	}
	if len(e.ak.logouts) != 1 || e.ak.logouts[0] != "rt_1" {
		t.Fatalf("logout revoked %v, want the session's refresh token", e.ak.logouts)
	}
	if gone := r.cookies[sessionCookie]; gone == nil || gone.MaxAge >= 0 || gone.Value != "" {
		t.Fatalf("session cookie not cleared: %+v", gone)
	}
	if home := e.do(t, "GET", "/", []*http.Cookie{c}, nil, ""); !strings.Contains(home.body, `href="/login"`) {
		t.Fatal("the old cookie still signs in")
	}
	if r := e.do(t, "POST", "/apps/web/start", []*http.Cookie{c}, url.Values{"csrf": {csrf}}, ""); r.code != http.StatusUnauthorized {
		t.Fatalf("the old cookie still acts: %d", r.code)
	}
	if out := e.do(t, "GET", "/signed-out", nil, nil, ""); out.code != 200 || !strings.Contains(out.body, "signed out") {
		t.Fatalf("signed-out page: %d", out.code)
	}
}

func TestDashboardBrowserPosts(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	jar := []*http.Cookie{c}
	browser := func(origin, site string) http.Header {
		h := http.Header{}
		h.Set("Origin", origin)
		h.Set("Sec-Fetch-Site", site)
		return h
	}
	restart := url.Values{"csrf": {csrf}, "confirm": {"web"}}
	for _, h := range []http.Header{browser(publicURL, "cross-site"), browser("null", "cross-site"), browser("https://evil.example", "same-site"), browser("null", "")} {
		r := e.doHeaders(t, "POST", "/apps/web/restart", jar, restart, h)
		if r.code != http.StatusForbidden || !strings.Contains(r.body, "Cross-origin request refused.") {
			t.Errorf("restart with %v: %d", h, r.code)
		}
		if r := e.doHeaders(t, "POST", "/logout", jar, url.Values{"csrf": {csrf}}, h); r.code != http.StatusForbidden {
			t.Errorf("logout with %v: %d", h, r.code)
		}
	}
	if w := e.armWrites(); len(w) != 0 || !e.signedInWith(t, c) {
		t.Fatalf("a cross-site post acted: %v", w)
	}
	if !strings.Contains(e.logs.String(), `"msg":"dashboard.cross-origin","origin":"null","path":"/logout"`) {
		t.Fatalf("refusal not logged: %s", e.logs.String())
	}
	same := browser("null", "same-origin")
	if r := e.doHeaders(t, "POST", "/apps/web/restart", jar, url.Values{"csrf": {"forged"}, "confirm": {"web"}}, same); r.code != http.StatusForbidden {
		t.Fatalf("same-origin restart without the token: %d", r.code)
	}
	if r := e.doHeaders(t, "POST", "/apps/web/restart", jar, restart, same); r.code != http.StatusSeeOther || r.header.Get("Location") != "/apps/web?done=restart" {
		t.Fatalf("same-origin restart with Origin null: %d %s", r.code, r.body)
	}
	if w := e.armWrites(); len(w) != 2 {
		t.Fatalf("restart did not reach ARM: %v", w)
	}
	r := e.doHeaders(t, "POST", "/logout", jar, url.Values{"csrf": {csrf}}, same)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/signed-out" {
		t.Fatalf("same-origin logout with Origin null: %d %s", r.code, r.body)
	}
	if e.signedInWith(t, c) {
		t.Fatal("session kept after logout")
	}
}

func TestDashboardPagesSecure(t *testing.T) {
	v, b := buildinfo.Version, buildinfo.BuildTime
	buildinfo.Version, buildinfo.BuildTime = "v0.1.40", "2026-11-24-06-10-05"
	t.Cleanup(func() { buildinfo.Version, buildinfo.BuildTime = v, b })
	e := newDashboard(t)
	c, _ := e.session(t)
	footer := `<footer data-testid="site-footer"><span data-testid="build-version">shipelle v0.1.40 · 2026-11-24 06:10</span></footer>`
	for _, p := range []struct {
		path    string
		cookies []*http.Cookie
	}{{"/", nil}, {"/", []*http.Cookie{c}}, {"/apps/web", []*http.Cookie{c}}, {"/apps/nope", []*http.Cookie{c}}, {"/signed-out", nil}, {"/?code=dev&state=x", nil}} {
		r := e.do(t, "GET", p.path, p.cookies, nil, "")
		if !strings.Contains(r.body, footer) {
			t.Errorf("%s: no footer", p.path)
		}
		if !strings.Contains(r.body, `<link rel="icon" href="/favicon.svg" type="image/svg+xml">`) || !strings.Contains(r.body, `<link rel="icon" href="/favicon.ico" sizes="any">`) {
			t.Errorf("%s: no favicon links", p.path)
		}
		h := r.header
		if h.Get("Content-Security-Policy") != front.ContentPolicy || h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "same-origin" {
			t.Errorf("%s headers: %v", p.path, h)
		}
	}
	if front.ContentPolicy != "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'" {
		t.Fatalf("csp: %s", front.ContentPolicy)
	}
	for _, c := range []struct{ path, ctype, sum string }{
		{"/favicon.svg", "image/svg+xml", "2e80ede44929e6e21e31ba0f7bea4d07db61e04f628baf915a11d26ee7b5fbd2"},
		{"/static/favicon.svg", "image/svg+xml", "2e80ede44929e6e21e31ba0f7bea4d07db61e04f628baf915a11d26ee7b5fbd2"},
		{"/favicon.ico", "image/x-icon", "40b7f82debfadc88a95f23494fad06c9237a052d44a97c79c61b14902ef24c8a"},
	} {
		icon := e.do(t, "GET", c.path, nil, nil, "")
		sum := sha256.Sum256([]byte(icon.body))
		if icon.code != 200 || icon.header.Get("Content-Type") != c.ctype || hex.EncodeToString(sum[:]) != c.sum {
			t.Fatalf("%s: %d %s %x", c.path, icon.code, icon.header.Get("Content-Type"), sum)
		}
	}
	if js := e.do(t, "GET", "/static/theme.js", nil, nil, ""); js.code != 200 || !strings.Contains(js.header.Get("Content-Type"), "javascript") || !strings.Contains(js.body, `"shipelle-theme"`) {
		t.Fatalf("theme.js: %d %s", js.code, js.header.Get("Content-Type"))
	}
	if css := e.do(t, "GET", "/static/site.css", nil, nil, ""); css.code != 200 || !strings.HasPrefix(css.header.Get("Content-Type"), "text/css") || !strings.Contains(css.body, "--control-h") {
		t.Fatalf("css: %d", css.code)
	}
	for _, p := range []string{"/static/", "/static/other.js", "/app.js", "/config.json", "/index.html"} {
		if r := e.do(t, "GET", p, nil, nil, ""); r.code != 404 {
			t.Errorf("%s: %d", p, r.code)
		}
	}
	if r := e.doHeaders(t, "GET", "/v1/apps", nil, nil, marked(http.Header{})); r.code != 401 {
		t.Fatalf("the API still needs a token: %d", r.code)
	}
}

func TestDashboardInstallPanel(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	command := `<code class="command" data-testid="install-command">curl -fsSL ` + publicURL + `/download/install.sh | bash -s -- --from ` + publicURL + `</code>`
	install := []string{"Install the CLI", "shipelle v0.1.40, the same release as this server", command,
		`<a href="/download/dev-linux-amd64" download="dev-linux-amd64">dev-linux-amd64</a>`, "aaaa1111", "bbbb2222",
		`<a href="/download/dev-darwin-arm64" download="dev-darwin-arm64">`, `<a href="/download/SHA256SUMS">SHA256SUMS</a>`}

	front := e.do(t, "GET", "/", nil, nil, "")
	if front.code != 200 || !strings.Contains(front.body, `href="/login"`) || !strings.Contains(front.body, `data-testid="sign-in"`) {
		t.Fatalf("anonymous front page: %d %s", front.code, front.body)
	}
	for _, s := range append([]string{"/download/", "curl -fsSL", "SHA-256", `href="/install"`}, install...) {
		if strings.Contains(front.body, s) {
			t.Errorf("anonymous front page shows %s", s)
		}
	}

	for _, p := range []string{"/landing", "/install"} {
		anon := e.do(t, "GET", p, nil, nil, "")
		if anon.code != http.StatusSeeOther || anon.header.Get("Location") != "/" || strings.Contains(anon.body, "/download/") {
			t.Fatalf("anonymous %s: %d %s %s", p, anon.code, anon.header.Get("Location"), anon.body)
		}
	}

	c, _ := e.session(t)
	landing := e.do(t, "GET", "/landing", []*http.Cookie{c}, nil, "")
	if landing.code != http.StatusSeeOther || landing.header.Get("Location") != "/" {
		t.Fatalf("signed-in /landing goes to the apps: %d %s", landing.code, landing.header.Get("Location"))
	}
	inst := e.do(t, "GET", "/install", []*http.Cookie{c}, nil, "")
	if inst.code != 200 || !strings.Contains(inst.body, `<a class="button" href="/" data-testid="apps-link">`) || !strings.Contains(inst.body, "dev@example.com") {
		t.Fatalf("signed-in /install: %d %s", inst.code, inst.body)
	}
	for _, s := range install {
		if !strings.Contains(inst.body, s) {
			t.Errorf("/install lacks %s", s)
		}
	}

	apps := e.do(t, "GET", "/", []*http.Cookie{c}, nil, "")
	if apps.code != 200 || !strings.Contains(apps.body, `<a href="/install" data-testid="install-link">`) || !strings.Contains(apps.body, "<h1>Apps</h1>") || !strings.Contains(apps.body, `<div class="scroll" data-testid="apps-scroll"><table>`) {
		t.Fatalf("signed-in home: %d %s", apps.code, apps.body)
	}
	if strings.Contains(apps.body, command) {
		t.Errorf("the apps page repeats the install panel")
	}

	if r := e.do(t, "GET", "/download/", nil, nil, ""); r.code != 200 || !strings.Contains(r.body, `"version":"v0.1.40"`) {
		t.Fatalf("download index: %d %s", r.code, r.body)
	}
	for _, p := range []string{"/download/install.sh", "/download/SHA256SUMS", "/download/dev-linux-amd64"} {
		if r := e.do(t, "GET", p, nil, nil, ""); r.code != 200 {
			t.Fatalf("%s without sign-in: %d", p, r.code)
		}
	}
}

func TestDashboardLandingWithoutDownloads(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	e.server.Dist = t.TempDir()
	c, _ := e.session(t)
	r := e.do(t, "GET", "/install", []*http.Cookie{c}, nil, "")
	if r.code != 200 || !strings.Contains(r.body, `data-testid="no-install"`) || strings.Contains(r.body, "Install the CLI</h2>") {
		t.Fatalf("/install with no downloads: %d %s", r.code, r.body)
	}
}

func TestLoadUI(t *testing.T) {
	t.Parallel()
	ak := newFakeClerkWeb(t)
	fv := newFakeVault(t)
	vault := Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client()}
	cfg := dashConfig(ak)
	if _, err := LoadUI(context.Background(), cfg, vault, nil, nil); err == nil || !strings.Contains(err.Error(), "no shipelle--clerk-client-secret secret: set it with shipelle secrets set shipelle clerk-client-secret") {
		t.Fatalf("no secret: %v", err)
	}
	fv.secrets[DefaultClerkSecretName] = fakeAPIKey
	if _, err := LoadUI(context.Background(), cfg, vault, nil, nil); err == nil {
		t.Fatal("a bare clerk-client-secret was read; the secret is the app secret shipelle--clerk-client-secret")
	}
	fv.secrets["shipelle--clerk-client-secret"] = "  "
	if _, err := LoadUI(context.Background(), cfg, vault, nil, nil); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty secret: %v", err)
	}
	fv.secrets["shipelle--clerk-client-secret"] = fakeAPIKey + "\n"
	ui, err := LoadUI(context.Background(), cfg, vault, ak.client(), nil)
	if err != nil || ui.Clerk.Secret != fakeAPIKey || ui.Clerk.ClientID != testWebClient || ui.Clerk.Issuer != testIssuer || !ui.Front.Sessions.Secure || ui.Front.PublicURL != publicURL {
		t.Fatalf("loaded: %v %+v", err, ui)
	}
	noClient := cfg
	noClient.ClerkDashboardClientID = ""
	if _, err := LoadUI(context.Background(), noClient, vault, nil, nil); err == nil || !strings.Contains(err.Error(), "SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID") {
		t.Fatalf("no dashboard client: %v", err)
	}
	for _, tok := range fv.tokens {
		if tok != "Bearer vault-tok" {
			t.Fatalf("vault read with %q, not the server's identity", tok)
		}
	}
	noSelf := cfg
	noSelf.Self = ""
	if _, err := LoadUI(context.Background(), noSelf, vault, nil, nil); err == nil || !strings.Contains(err.Error(), "CONTAINER_APP_NAME is not set") {
		t.Fatalf("no Self: %v", err)
	}
	cfg.PublicURL = ""
	if _, err := LoadUI(context.Background(), cfg, vault, nil, nil); err == nil || !strings.Contains(err.Error(), "SHIPELLE_SERVER_PUBLIC_URL") {
		t.Fatalf("no public URL: %v", err)
	}
	cfg.PublicURL = "http://127.0.0.1:18080"
	if ui, _ := LoadUI(context.Background(), cfg, vault, nil, nil); ui.Front.Sessions.Secure {
		t.Fatal("a plain-http public URL sets Secure cookies the browser would drop")
	}
}

func TestClerkClientURLs(t *testing.T) {
	t.Parallel()
	ak := newFakeClerkWeb(t)
	c := &Clerk{Issuer: testIssuer, ClientID: testWebClient, Secret: fakeAPIKey, HTTP: ak.client()}
	raw, err := c.AuthURL(context.Background(), "st", "verifier-verifier-verifier-verifier-verifier", "https://shipelle.example.com/")
	u, _ := url.Parse(raw)
	if err != nil || u.Scheme+"://"+u.Host+u.Path != testIssuer+"/oauth/authorize" || u.Query().Get("prompt") != "login" || u.Query().Get("state") != "st" ||
		u.Query().Get("code_challenge") != pkceChallenge("verifier-verifier-verifier-verifier-verifier") {
		t.Fatalf("auth url: %s %v", raw, err)
	}
	if err := c.CheckClient(context.Background()); err != nil {
		t.Fatalf("the dashboard client check with the right secret: %v", err)
	}
	c.Secret = "wrong"
	if err := c.CheckClient(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid_client") {
		t.Fatalf("the dashboard client check with a wrong secret: %v", err)
	}
	for email, ok := range map[string]bool{"a@example.com": true, "A@EXAMPLE.COM": true, "a@example.com.evil.com": false, "a@sub.example.com": false, "example.com": false, "@example.com": false} {
		if inDomain(email, "example.com") != ok {
			t.Errorf("inDomain(%q)", email)
		}
	}
}

func (e *dashEnv) signedInWith(t *testing.T, c *http.Cookie) bool {
	t.Helper()
	return strings.Contains(e.do(t, "GET", "/", []*http.Cookie{c}, nil, "").body, `data-testid="me"`)
}

func testSessions(t *testing.T, key string) *front.Sessions {
	t.Helper()
	s, err := front.NewSessions(key, true, "example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sealed(t *testing.T, s *front.Sessions, id Identity) (*http.Cookie, error) {
	t.Helper()
	rec := httptest.NewRecorder()
	if _, err := s.Create(rec, id); err != nil {
		return nil, err
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c, nil
		}
	}
	t.Fatal("no session cookie set")
	return nil, nil
}

func peek(s *front.Sessions, value string) (front.Session, bool) {
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: value})
	return s.Peek(req)
}

func TestSessionSeal(t *testing.T) {
	t.Parallel()
	s := testSessions(t, fakeAPIKey)
	exp := time.Now().Add(5 * time.Minute).Truncate(time.Second)
	id := Identity{UserID: "user_dev", Email: "dev@example.com", SessionID: "session_dev", RefreshToken: "rt_secret_value", Expires: exp}
	c, err := sealed(t, s, id)
	if err != nil {
		t.Fatal(err)
	}
	strictCookie(t, c)
	for _, clear := range []string{"dev@example.com", "rt_secret_value", "user_dev", "session_dev"} {
		if strings.Contains(c.Value, clear) || strings.Contains(c.Value, base64.RawURLEncoding.EncodeToString([]byte(clear))) {
			t.Fatalf("cookie carries %s in clear", clear)
		}
	}
	got, ok := peek(s, c.Value)
	if !ok || got.UserID != id.UserID || got.Email != id.Email || got.SID != id.SessionID || got.Refresh != id.RefreshToken || !got.Expires.Equal(exp) || len(got.CSRF) < 32 {
		t.Fatalf("round trip: %v %+v", ok, got)
	}
	if got, ok := peek(testSessions(t, fakeAPIKey), c.Value); !ok || got.CSRF == "" {
		t.Fatal("a new front.Sessions with the same key refused the cookie")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(c.Value)
	for i := range raw {
		bad := bytes.Clone(raw)
		bad[i] ^= 0x01
		if _, ok := peek(s, base64.RawURLEncoding.EncodeToString(bad)); ok {
			t.Fatalf("a cookie with byte %d flipped opened", i)
		}
	}
	for name, v := range map[string]string{"truncated": c.Value[:len(c.Value)-4], "short": "abc", "not base64": "!!!", "empty json": base64.RawURLEncoding.EncodeToString(make([]byte, 40))} {
		if _, ok := peek(s, v); ok {
			t.Errorf("%s cookie opened", name)
		}
	}
	if _, ok := peek(testSessions(t, "sk_test_other_key"), c.Value); ok {
		t.Fatal("a cookie sealed under another API key opened")
	}
	if _, err := front.NewSessions("", true, "example.com", nil); err == nil {
		t.Fatal("sessions without a key")
	}
}

func TestSessionCookieSize(t *testing.T) {
	t.Parallel()
	s := testSessions(t, fakeAPIKey)
	long := func(n int) string { return strings.Repeat("x", n) }
	c, err := sealed(t, s, Identity{UserID: "user_" + long(40), Email: long(244) + "@example.com", SessionID: "session_" + long(40),
		RefreshToken: long(512), Expires: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(c.String()); n >= 4096 {
		t.Fatalf("worst-case session cookie is %d bytes", n)
	}
	if _, err := sealed(t, s, Identity{UserID: "u", Email: "a@example.com", RefreshToken: long(4000)}); err == nil || !strings.Contains(err.Error(), "over the 4096") {
		t.Fatalf("an oversized cookie was set: %v", err)
	}
}

func TestDashboardSessionSurvivesRestart(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	e.restart(t)
	if !e.signedInWith(t, c) {
		t.Fatal("a restart signed the user out")
	}
	r := e.do(t, "POST", "/apps/web/start", []*http.Cookie{c}, url.Values{"csrf": {csrf}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/apps/web?done=start" {
		t.Fatalf("an action after the restart: %d %s", r.code, r.body)
	}
	if len(e.ak.refreshes) != 0 {
		t.Fatalf("a fresh access token was refreshed: %v", e.ak.refreshes)
	}
	e.fv.secrets["shipelle--clerk-client-secret"] = "sk_test_rotated"
	e.restart(t)
	home := e.do(t, "GET", "/", []*http.Cookie{c}, nil, "")
	if !strings.Contains(home.body, `href="/login"`) || strings.Contains(home.body, `data-testid="me"`) {
		t.Fatal("a cookie sealed under the old API key still signs in")
	}
	if gone := home.cookies[sessionCookie]; gone == nil || gone.MaxAge >= 0 {
		t.Fatalf("the refused cookie was not cleared: %+v", gone)
	}
}

func TestDashboardRefresh(t *testing.T) {
	t.Parallel()
	for name, ttl := range map[string]time.Duration{"about to expire": 5 * time.Second, "near expiry": 30 * time.Second} {
		t.Run(name, func(t *testing.T) {
			e := newDashboard(t)
			e.ak.ttl = ttl
			r, c := e.signIn(t, "dev")
			if r.code != http.StatusSeeOther || c == nil {
				t.Fatalf("sign-in: %d", r.code)
			}
			home := e.do(t, "GET", "/", []*http.Cookie{c}, nil, "")
			next := home.cookies[sessionCookie]
			if !strings.Contains(home.body, `data-testid="me"`) || next == nil || next.Value == "" || next.Value == c.Value {
				t.Fatalf("not refreshed and reissued: %s %+v", home.body, next)
			}
			strictCookie(t, next)
			if len(e.ak.refreshes) != 1 || e.ak.refreshes[0] != "rt_1" || e.ak.secrets[len(e.ak.secrets)-1] != fakeAPIKey {
				t.Fatalf("refresh sent %v with %v", e.ak.refreshes, e.ak.secrets)
			}
			sess, ok := peek(e.ui.Front.Sessions, next.Value)
			if !ok || sess.Refresh != "rt_2" || sess.SID != "session_dev" || sess.Email != "dev@example.com" {
				t.Fatalf("reissued session: %v %+v", ok, sess)
			}
			old, _ := peek(e.ui.Front.Sessions, c.Value)
			if sess.CSRF != old.CSRF {
				t.Fatal("a refresh changed the CSRF token")
			}
			if again := e.do(t, "GET", "/", []*http.Cookie{c}, nil, ""); !strings.Contains(again.body, `data-testid="me"`) || len(e.ak.refreshes) != 1 {
				t.Fatalf("a concurrent use of the old cookie did not share the refresh: %v", e.ak.refreshes)
			}
		})
	}
	e := newDashboard(t)
	e.ak.ttl = 5 * time.Minute
	c, _ := e.session(t)
	e.do(t, "GET", "/apps/web", []*http.Cookie{c}, nil, "")
	if len(e.ak.refreshes) != 0 {
		t.Fatalf("a fresh access token was refreshed: %v", e.ak.refreshes)
	}
}

func TestDashboardRefreshRefused(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*fakeClerkWeb){
		"invalid grant": func(f *fakeClerkWeb) { f.refuse = true },
		"outsider":      func(f *fakeClerkWeb) { f.refreshAs = "outsider" },
		"unverified":    func(f *fakeClerkWeb) { f.refreshAs = "unverified" },
	} {
		t.Run(name, func(t *testing.T) {
			e := newDashboard(t)
			e.ak.ttl = 30 * time.Second
			_, c := e.signIn(t, "dev")
			set(e.ak)
			home := e.do(t, "GET", "/", []*http.Cookie{c}, nil, "")
			if !strings.Contains(home.body, `href="/login"`) || strings.Contains(home.body, `data-testid="me"`) {
				t.Fatalf("a refused refresh stayed signed in: %s", home.body)
			}
			if gone := home.cookies[sessionCookie]; gone == nil || gone.MaxAge >= 0 {
				t.Fatalf("cookie not cleared: %+v", gone)
			}
			if r := e.do(t, "GET", "/apps/web", []*http.Cookie{c}, nil, ""); r.code != http.StatusSeeOther || r.header.Get("Location") != "/" {
				t.Fatalf("app page after a refused refresh: %d", r.code)
			}
			if r := e.do(t, "POST", "/apps/web/start", []*http.Cookie{c}, url.Values{"csrf": {"x"}}, ""); r.code != http.StatusUnauthorized {
				t.Fatalf("action after a refused refresh: %d", r.code)
			}
		})
	}
}

func TestConfigDashboard(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	get := func(k string) string { return env[k] }
	c, err := ConfigFromEnv(get)
	if err != nil || c.PublicURL != "https://shipelle.example.com" || c.ClerkIssuer != "" || c.ClerkCLIClientID != "" || c.ClerkDashboardClientID != "" ||
		c.ClerkSecretName != "clerk-client-secret" || c.Domain != testDomain || c.LogsURL != "https://api.loganalytics.io" {
		t.Fatalf("defaults (no Clerk instance is built in): %v %+v", err, c)
	}
	env["SHIPELLE_SERVER_PUBLIC_URL"] = "http://127.0.0.1:18080/"
	env["SHIPELLE_SERVER_CLERK_ISSUER"] = " https://clerk.shipelle.example.com/ "
	env["SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID"] = "cli1"
	env["SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID"] = "web1"
	env["SHIPELLE_SERVER_CLERK_SECRET_NAME"] = "other-secret"
	env["SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN"] = " EXAMPLE.org "
	c, _ = ConfigFromEnv(get)
	if c.PublicURL != "http://127.0.0.1:18080" || c.ClerkIssuer != "https://clerk.shipelle.example.com" || c.ClerkCLIClientID != "cli1" || c.ClerkDashboardClientID != "web1" || c.ClerkSecretName != "other-secret" || c.Domain != "example.org" {
		t.Fatalf("overrides: %+v", c)
	}
	delete(env, "SHIPELLE_SERVER_PUBLIC_URL")
	delete(env, "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN")
	if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), "SHIPELLE_SERVER_PUBLIC_URL, SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN") {
		t.Fatalf("no built-in public URL or email domain: %v", err)
	}
}

func TestSecretsOfOwnApp(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	fv := newFakeVault(t)
	s := &Server{
		Env:    "dev",
		Auth:   NewAuthenticator(is.config(), is.srv.Client()),
		Vault:  Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		Log:    slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)),
		Self:   "shipelle",
		Admins: []string{"dev@example.com"},
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	e := &apiEnv{is: is, fv: fv, srv: srv}
	dev := is.sign("k1", claims(nil))
	if code, body := e.call(t, "PUT", "/v1/apps/shipelle/secrets/clerk-client-secret", dev, `{"value":"sk_test_set"}`); code != 204 {
		t.Fatalf("set on the server's own app: %d %s", code, body)
	}
	if v, ok := fv.value("shipelle--clerk-client-secret"); !ok || v != "sk_test_set" {
		t.Fatalf("vault holds %q %v", v, ok)
	}
	if code, body := e.call(t, "GET", "/v1/apps/shipelle/secrets", dev, ""); code != 200 || !strings.Contains(body, `"clerk-client-secret"`) {
		t.Fatalf("list on the server's own app: %d %s", code, body)
	}
	fv.secrets["shipelle--clerk-client-secret"] = fakeAPIKey
	ak := newFakeClerkWeb(t)
	ui, err := LoadUI(context.Background(), dashConfig(ak), s.Vault, nil, nil)
	if err != nil || ui.Clerk.Secret != fakeAPIKey {
		t.Fatalf("the secret shipelle secrets set wrote is the one the dashboard reads: %v", err)
	}
}

func TestDashboardShowsEveryURL(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	apps := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	const selfAzure, webAzure = "shipelle.example-1.westeurope.azurecontainerapps.io", "web.example-1.westeurope.azurecontainerapps.io"
	e.az.ARM[apps] = `{"value":[
		{"name":"shipelle","tags":{"Access":"public"},"properties":{"latestRevisionName":"shipelle--1","configuration":{"ingress":{"external":true,"fqdn":"` + selfAzure + `","customDomains":[{"name":"shipelle.example.org","bindingType":"SniEnabled","certificateId":"/c/shipelle"}]}}}},
		{"name":"web","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"latestRevisionName":"web--r2","configuration":{"ingress":{"external":true,"fqdn":"` + webAzure + `"}}}},
		{"name":"api","tags":{"Access":"internal"},"properties":{"latestRevisionName":"api--r1","configuration":{"ingress":{"external":false,"fqdn":"api.internal.example"}}}}
	]}`
	e.az.ARM[apps+"/shipelle"] = `{"name":"shipelle","tags":{"Access":"public"},"properties":{"configuration":{"ingress":{"external":true,"fqdn":"` + selfAzure + `","customDomains":[{"name":"shipelle.example.org","bindingType":"SniEnabled","certificateId":"/c/shipelle"}]}}}}`
	e.az.ARM[apps+"/shipelle/revisions"] = `{"value":[]}`
	_, c := e.signIn(t, "dev")
	home := e.do(t, "GET", "/?f=", []*http.Cookie{c}, nil, "")
	tbody := strings.SplitN(strings.SplitN(home.body, `<tbody id="rows" data-testid="rows">`, 2)[1], "</tbody>", 2)[0]
	detail := func(app string) string {
		t.Helper()
		row := strings.SplitN(strings.SplitN(tbody, `<a href="/apps/`+app+`">`, 2)[1], "</tr>", 2)[0]
		return strings.SplitN(strings.SplitN(row, `<td class="detail" data-testid="detail">`, 2)[1], "</td>", 2)[0]
	}
	for app, want := range map[string]string{
		"shipelle": `url: <a href="https://shipelle.example.org" rel="noopener noreferrer" data-testid="list-url">https://shipelle.example.org</a><br>replicas: 0<br>image: `,
		"web":      `url:<br>replicas: 2<br>image: `,
		"api":      `url:<br>replicas: 0<br>image: `,
	} {
		if got := detail(app); got != want {
			t.Errorf("%s detail cell:\n got %s\nwant %s", app, got, want)
		}
	}
	for _, s := range []string{"azurecontainerapps.io", "api.internal.example", "revision", "Entra", "sign-in", "Sign in", "Clerk", "private (Entra sign-in)", `<span class="muted">internal</span>`} {
		if strings.Contains(tbody, s) {
			t.Errorf("the apps list shows %q", s)
		}
	}
	for _, s := range []string{`data-testid="tag">access:private</a>`, `data-testid="tag">access:internal</a>`} {
		if !strings.Contains(home.body, s) {
			t.Errorf("apps page lacks %s", s)
		}
	}
	page := e.do(t, "GET", "/apps/shipelle", []*http.Cookie{c}, nil, "")
	if page.code != 200 || !strings.Contains(page.body, `href="https://shipelle.example.org"`) || !strings.Contains(page.body, `href="https://`+selfAzure+`"`) || strings.Contains(page.body, "private (Entra sign-in)") {
		t.Fatalf("app page: %d %s", page.code, page.body)
	}
	web := e.do(t, "GET", "/apps/web", []*http.Cookie{c}, nil, "")
	if !strings.Contains(web.body, `href="https://`+webAzure+`"`) {
		t.Fatalf("web page: %s", web.body)
	}
}

func TestDashboardShowsProtectedApps(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	apps := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	e.az.ARM[apps] = `{"value":[
		{"name":"guarded","tags":{"Protected":"true"},"properties":{"latestRevisionName":"guarded--1"}},
		{"name":"web","tags":{"ManagedBy":"shipelle"},"properties":{"latestRevisionName":"web--r2"}}
	]}`
	e.az.ARM[apps+"/guarded"] = `{"name":"guarded","tags":{"Protected":"true"},"properties":{}}`
	e.az.ARM[apps+"/guarded/revisions"] = `{"value":[]}`
	_, c := e.signIn(t, "dev")
	home := e.do(t, "GET", "/?f=", []*http.Cookie{c}, nil, "")
	if strings.Contains(home.body, `data-testid="protected"`) || strings.Contains(home.body, `class="badge`) {
		t.Fatalf("apps page shows a protected badge beside an app's name:\n%s", home.body)
	}
	row := func(app string) string {
		return strings.SplitN(strings.SplitN(home.body, `<a href="/apps/`+app+`">`, 2)[1], "</tr>", 2)[0]
	}
	chip := `<a class="tag tag-protected" href="/?f=protected%3Ayes" title="Filter by protected:yes" data-testid="tag">protected:yes</a>`
	guarded := row("guarded")
	if !strings.Contains(guarded, chip) || strings.Contains(strings.Replace(guarded, chip, "", 1), "protected") {
		t.Fatalf("guarded's row is not marked protected by its protected:yes chip alone: %s", guarded)
	}
	if strings.Contains(row("web"), "protected") {
		t.Fatalf("web's row is marked protected: %s", row("web"))
	}
	page := e.do(t, "GET", "/apps/guarded", []*http.Cookie{c}, nil, "")
	if page.code != 200 || !strings.Contains(page.body, "<dt>Protected</dt>") || !strings.Contains(page.body, "yes (tag Protected=true)") {
		t.Fatalf("app page: %d %s", page.code, page.body)
	}
	web := e.do(t, "GET", "/apps/web", []*http.Cookie{c}, nil, "")
	if strings.Contains(web.body, "<dt>Protected</dt>") {
		t.Fatal("an unprotected app shows as protected")
	}
}

func TestDashboardRefusesProtectedActions(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	apps := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	e.az.ARM[apps+"/guarded"] = `{"name":"guarded","tags":{"Protected":"true"},"properties":{}}`
	c, csrf := e.session(t)
	jar := []*http.Cookie{c}
	for _, f := range []struct {
		path string
		form url.Values
	}{
		{"/apps/guarded/stop", url.Values{"csrf": {csrf}, "confirm": {"guarded"}}},
		{"/apps/guarded/scale", url.Values{"csrf": {csrf}, "min": {"0"}, "max": {"1"}}},
		{"/apps/guarded/destroy", url.Values{"csrf": {csrf}, "confirm": {"guarded"}}},
	} {
		r := e.do(t, "POST", f.path, jar, f.form, publicURL)
		if r.code != http.StatusConflict || !strings.Contains(r.body, "it is protected (tag Protected=true)") {
			t.Errorf("%s: %d %s", f.path, r.code, r.body)
		}
	}
	if w := e.armWrites(); len(w) != 0 {
		t.Fatalf("refused actions reached ARM: %v", w)
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.destroy refused","caller":"dev@example.com","oid":"user_dev","env":"dev","app":"guarded","reason":"refusing to destroy guarded: it is protected (tag Protected=true); shipelle does not change a protected app"`) {
		t.Fatalf("the refused delete is not logged with the person: %s", e.logs.String())
	}
}

func TestDashboardAllowedEmailDomainSetting(t *testing.T) {
	t.Parallel()
	ak := newFakeClerkWeb(t)
	cfg := dashConfig(ak)
	cfg.Domain = "example.org"
	fv := newFakeVault(t)
	fv.secrets["shipelle--clerk-client-secret"] = fakeAPIKey
	vault := Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client()}
	ui, err := LoadUI(context.Background(), cfg, vault, ak.client(), NewAuthenticator(cfg, ak.client()))
	if err != nil {
		t.Fatal(err)
	}
	id, err := ui.Clerk.Authenticate(context.Background(), "dev", "verifier", publicURL+"/")
	if err != nil || id.Email != "dev@example.com" {
		t.Fatalf("exchange: %+v %v", id, err)
	}
	if inDomain(id.Email, ui.Front.Domain) {
		t.Fatal("an @example.com user passes the dashboard's domain check when the setting is example.org")
	}
	if ui.Front.Domain != "example.org" || ui.Front.Sessions.Domain != "example.org" {
		t.Fatalf("the dashboard and its sessions use %q and %q", ui.Front.Domain, ui.Front.Sessions.Domain)
	}
}

func TestDashboardAppsFilter(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	list := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	e.az.ARM[list] = `{"value":[
		{"name":"web","tags":{"ManagedBy":"shipelle","Access":"public"},"properties":{"latestRevisionName":"web--r2","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"web.dev.example.com"}},"template":{"containers":[{"image":"acr.example/web:1.2.0"}]}}},
		{"name":"quiet","tags":{"ManagedBy":"shipelle","Access":"private"},"properties":{"latestRevisionName":"quiet--r1","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"quiet.dev.example.com"}},"template":{"containers":[{"image":"acr.example/quiet:3"}]}}},
		{"name":"parked","tags":{"ManagedBy":"shipelle","Access":"internal"},"properties":{"latestRevisionName":"parked--r1","runningStatus":"Stopped","configuration":{"ingress":{"external":false,"fqdn":"parked.internal.example"}},"template":{"containers":[{"image":"acr.example/parked:1"}]}}},
		{"name":"guarded","tags":{"Access":"internal","Protected":"true"},"properties":{"latestRevisionName":"guarded--r1","runningStatus":"Running","template":{"containers":[{"image":"acr.example/guarded:1"}]}}},
		{"name":"sick","tags":{"ManagedBy":"shipelle","Access":"public"},"properties":{"latestRevisionName":"sick--r1","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"sick.dev.example.com"}},"template":{"containers":[{"image":"acr.example/sick:1"}]}}},
		{"name":"failing","tags":{"ManagedBy":"shipelle","Access":"public"},"properties":{"latestRevisionName":"failing--r1","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"failing.dev.example.com"}},"template":{"containers":[{"image":"acr.example/failing:1"}]}}}
	]}`
	rev := func(name string, replicas int, health, state string) {
		app := list + "/" + strings.Split(name, "--")[0]
		body := `{"name":"` + name + `","properties":{"active":true,"replicas":` + itoa(replicas) + `,"healthState":"` + health + `","runningState":"` + state + `"}}`
		e.az.ARM[app+"/revisions/"+name] = body
		e.az.ARM[app+"/revisions"] = `{"value":[` + body + `]}`
	}
	rev("web--r2", 2, "Healthy", "Running")
	rev("quiet--r1", 0, "Healthy", "Running")
	rev("parked--r1", 0, "None", "Stopped")
	rev("guarded--r1", 1, "Healthy", "Running")
	rev("sick--r1", 1, "Unhealthy", "Running")
	rev("failing--r1", 1, "Healthy", "Failed")
	_, c := e.signIn(t, "dev")
	get := func(path string) string {
		t.Helper()
		r := e.do(t, "GET", path, []*http.Cookie{c}, nil, "")
		if r.code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, r.code, r.body)
		}
		return r.body
	}
	rows := func(body string) []string {
		var out []string
		for _, part := range strings.Split(body, `<tr data-testid="app-row">`)[1:] {
			name := strings.SplitN(strings.SplitN(part, `<a href="/apps/`, 2)[1], `"`, 2)[0]
			out = append(out, name)
		}
		return out
	}

	home := get("/")
	if got := strings.Join(rows(home), ","); got != "failing,guarded,sick,web" {
		t.Fatalf("default list %s: want every app running a replica now by name, parked (Stopped) and quiet (0 replicas) hidden", got)
	}
	for _, s := range []string{
		`data-testid="filter"`, `name="f" value="active:yes order:name"`,
		`<a class="tag " href="/?f=order%3Aname" title="Remove active:yes from the filter" data-testid="filter-chip">active:yes &times;</a>`,
		`<a class="tag " href="/?f=active%3Ayes" title="Remove order:name from the filter" data-testid="filter-chip">order:name &times;</a>`,
		`<a href="/?f=" data-testid="filter-all">Clear filter</a>`,
		`<span class="filter-count" title="shown / total in dev" data-testid="apps-count">4 / 6</span>`,
		"<thead><tr><th>App</th><th>URL / replicas / image</th></tr></thead>",
		`<a class="tag tag-access-public" href="/?f=active%3Ayes&#43;order%3Aname&#43;access%3Apublic" title="Filter by access:public" data-testid="tag">access:public</a>`,
		`<a class="tag " href="/?f=active%3Ayes&#43;order%3Aname" title="Filter by active:yes" data-testid="tag">active:yes</a>`,
		`data-testid="tag">protected:yes</a>`,
		`<td class="detail" data-testid="detail">url: <a href="https://web.dev.example.com" rel="noopener noreferrer" data-testid="list-url">https://web.dev.example.com</a><br>replicas: 2<br>image: acr.example/web:1.2.0</td>`,
	} {
		if !strings.Contains(home, s) {
			t.Errorf("apps page lacks %s", s)
		}
	}
	for _, s := range []string{"<th>Revision</th>", "<th>Image</th>", "<th>Replicas</th>", "revision: ", "web--r2", "<th>Access</th>", "<th>Health</th>", `data-testid="health"`, " of 6 in dev", ">All</a>", `data-testid="protected"`, `class="badge`} {
		if strings.Contains(home, s) {
			t.Errorf("apps page still has %s", s)
		}
	}
	all := get("/?f=")
	for _, class := range []string{"tag-access-public", "tag-access-private", "tag-access-internal", "tag-protected", "tag-health-healthy", "tag-health-unhealthy", "tag-health-failed"} {
		if !strings.Contains(all, "tag "+class+`"`) {
			t.Errorf("apps page has no element of class %s", class)
		}
	}
	for app, health := range map[string]string{"web": "healthy", "sick": "unhealthy", "failing": "failed", "guarded": "healthy"} {
		row := strings.SplitN(strings.SplitN(home, `<a href="/apps/`+app+`">`, 2)[1], "</tr>", 2)[0]
		if !strings.Contains(row, `<a class="tag tag-health-`+health+`" href="/?f=active%3Ayes&#43;order%3Aname&#43;health%3A`+health+`" title="Filter by health:`+health+`" data-testid="tag">health:`+health+"</a>") {
			t.Errorf("%s row health chip is not %s: %s", app, health, row)
		}
	}
	box := strings.SplitN(strings.SplitN(home, `<div class="filter-box">`, 2)[1], "</div>", 2)[0]
	if !strings.Contains(box, `data-testid="filter-input"`) || !strings.Contains(box, `data-testid="apps-count">4 / 6</span>`) {
		t.Errorf("the filter box does not hold the input and the shown / total count: %s", box)
	}
	chips := strings.SplitN(strings.SplitN(home, `<div class="filter-chips" data-testid="filter-chips">`, 2)[1], "</div>", 2)[0]
	if strings.Index(home, `<div class="filter-box">`) > strings.Index(home, `data-testid="filter-chips"`) || strings.Count(chips, `data-testid="filter-chip"`) != 2 || !strings.Contains(chips, `data-testid="filter-all">Clear filter</a>`) {
		t.Errorf("the chips and Clear filter are not on one row under the filter box: %s", chips)
	}
	if body := get("/?f=access%3Aprivate"); !strings.Contains(body, `data-testid="apps-count">1 / 6</span>`) {
		t.Error("the count does not read shown / total for access:private")
	}

	for path, want := range map[string]string{
		"/?f=":                               "failing,guarded,parked,quiet,sick,web",
		"/?f=active%3Ano":                    "parked,quiet",
		"/?f=access%3Aprivate":               "quiet",
		"/?f=active%3Ayes+access%3Ainternal": "guarded",
		"/?f=health%3Afailed":                "failing",
		"/?f=health%3Aunhealthy":             "sick",
		"/?f=protected%3Ayes":                "guarded",
		"/?f=we":                             "web",
		"/?f=acr.example%2Fquiet":            "quiet",
		"/?f=parked--r1":                     "parked",
		"/?f=order%3Areplicas":               "web,failing,guarded,sick,parked,quiet",
		"/?f=nothing-here":                   "",
	} {
		body := get(path)
		if got := strings.Join(rows(body), ","); got != want {
			t.Errorf("%s lists %s, want %s", path, got, want)
		}
		if want == "" && !strings.Contains(body, "No apps match this filter.") {
			t.Errorf("%s: no empty-filter message", path)
		}
	}
	if body := get("/?f=%3Cscript%3E"); strings.Contains(body, "<script>") || !strings.Contains(body, `value="&lt;script&gt;"`) {
		t.Fatal("the filter text is not escaped")
	}
}

func TestDashboardAppsOwnTags(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	list := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	e.az.ARM[list] = `{"value":[
		{"name":"web","tags":{"ManagedBy":"shipelle","Access":"public","ShipelleTag.group":"acme"},"properties":{"latestRevisionName":"web--r1","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"web.dev.example.com"}},"template":{"containers":[{"image":"acr.example/web:1"}]}}},
		{"name":"api","tags":{"Access":"internal","ShipelleTag.group":"acme"},"properties":{"latestRevisionName":"api--r1","runningStatus":"Running","template":{"containers":[{"image":"acr.example/api:1"}]}}},
		{"name":"notes","tags":{"Access":"private","ShipelleTag.group":"notes"},"properties":{"latestRevisionName":"notes--r1","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"notes.dev.example.com"}},"template":{"containers":[{"image":"acr.example/notes:1"}]}}},
		{"name":"plain","tags":{"Access":"public"},"properties":{"latestRevisionName":"plain--r1","runningStatus":"Running","configuration":{"ingress":{"external":true,"fqdn":"plain.dev.example.com"}},"template":{"containers":[{"image":"acr.example/plain:1"}]}}}
	]}`
	for _, name := range []string{"web", "api", "notes", "plain"} {
		rev := `{"name":"` + name + `--r1","properties":{"active":true,"replicas":1,"healthState":"Healthy","runningState":"Running"}}`
		e.az.ARM[list+"/"+name+"/revisions/"+name+"--r1"] = rev
		e.az.ARM[list+"/"+name+"/revisions"] = `{"value":[` + rev + `]}`
	}
	_, c := e.signIn(t, "dev")
	get := func(path string) string {
		t.Helper()
		r := e.do(t, "GET", path, []*http.Cookie{c}, nil, "")
		if r.code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, r.code, r.body)
		}
		return r.body
	}
	rows := func(body string) string {
		var out []string
		for _, part := range strings.Split(body, `<tr data-testid="app-row">`)[1:] {
			out = append(out, strings.SplitN(strings.SplitN(part, `<a href="/apps/`, 2)[1], `"`, 2)[0])
		}
		return strings.Join(out, ",")
	}
	home := get("/")
	if got := rows(home); got != "api,notes,plain,web" {
		t.Fatalf("default list %s", got)
	}
	web := strings.SplitN(strings.SplitN(home, `<a href="/apps/web">`, 2)[1], "</tr>", 2)[0]
	if !strings.Contains(web, `<a class="tag " href="/?f=active%3Ayes&#43;order%3Aname&#43;group%3Aacme" title="Filter by group:acme" data-testid="tag">group:acme</a>`) {
		t.Fatalf("web row has no group:acme chip: %s", web)
	}
	filtered := get("/?f=group%3Aacme")
	if got := rows(filtered); got != "api,web" {
		t.Fatalf("group:acme lists %s, want api,web", got)
	}
	if !strings.Contains(filtered, `data-testid="apps-count">2 / 4</span>`) || !strings.Contains(filtered, `data-testid="filter-chip">group:acme &times;</a>`) {
		t.Fatalf("filtered page count or chip: %s", filtered)
	}
	if got := rows(get("/?f=group%3Anotes")); got != "notes" {
		t.Fatalf("group:notes lists %s", got)
	}
}

func TestDashboardDeletesApp(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	jar := []*http.Cookie{c}
	for _, typed := range []string{"", "Web", "api", "web "} {
		form := url.Values{"csrf": {csrf}}
		if typed != "" {
			form.Set("confirm", typed)
		}
		r := e.do(t, "POST", "/apps/web/destroy", jar, form, publicURL)
		if r.code != http.StatusBadRequest || !strings.Contains(r.body, "Type web to confirm its deletion: nothing deleted.") {
			t.Errorf("confirm %q: %d %s", typed, r.code, r.body)
		}
	}
	if r := e.do(t, "POST", "/apps/web/destroy", nil, url.Values{"csrf": {csrf}, "confirm": {"web"}}, publicURL); r.code != http.StatusUnauthorized {
		t.Errorf("signed out: %d", r.code)
	}
	if r := e.do(t, "POST", "/apps/web/destroy", jar, url.Values{"confirm": {"web"}}, publicURL); r.code != http.StatusForbidden {
		t.Errorf("no csrf: %d", r.code)
	}
	if w := e.armWrites(); len(w) != 0 {
		t.Fatalf("an unconfirmed delete reached ARM: %v", w)
	}
	if _, ok := e.fv.value("web--db-password"); !ok {
		t.Fatal("an unconfirmed delete removed the app's secrets")
	}
	r := e.do(t, "POST", "/apps/web/destroy", jar, url.Values{"csrf": {csrf}, "confirm": {"web"}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/?done=destroy&app=web" {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if got := e.armWrites(); strings.Join(got, ",") != "DELETE web" {
		t.Fatalf("ARM writes: %v", got)
	}
	if _, ok := e.fv.value("web--db-password"); ok {
		t.Fatal("the app's secret survived its delete")
	}
	if !strings.Contains(e.logs.String(), `"msg":"app.destroy","caller":"dev@example.com","oid":"user_dev","env":"dev","app":"web"`) {
		t.Fatalf("delete not audited with the person: %s", e.logs.String())
	}
	home := e.do(t, "GET", "/?done=destroy&app=web", jar, nil, "")
	if !strings.Contains(home.body, "Deleted web.") {
		t.Fatalf("no notice after delete: %s", home.body)
	}
	if odd := e.do(t, "GET", "/?done=destroy&app=%3Cb%3E", jar, nil, ""); strings.Contains(odd.body, "Deleted") {
		t.Fatal("a notice names an invalid app")
	}
	gone := e.do(t, "POST", "/apps/web/destroy", jar, url.Values{"csrf": {csrf}, "confirm": {"web"}}, publicURL)
	if gone.code != http.StatusNotFound || !strings.Contains(gone.body, "app not found in env dev") {
		t.Fatalf("delete of a gone app: %d %s", gone.code, gone.body)
	}
	e.az.Fail["DELETE "+azfake.GroupPath+"/providers/Microsoft.App/containerApps/web"] = http.StatusNoContent
	gone = e.do(t, "POST", "/apps/web/destroy", jar, url.Values{"csrf": {csrf}, "confirm": {"web"}}, publicURL)
	if gone.code != http.StatusNotFound || !strings.Contains(gone.body, "app not found in env dev") {
		t.Fatalf("delete of a gone app that Azure answers with 204: %d %s", gone.code, gone.body)
	}
}
