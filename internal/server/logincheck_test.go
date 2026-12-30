package server

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type deviceFake struct {
	is      *issuer
	refuse  bool
	calls   []string
	clients []string
}

func newLoginEnv(t *testing.T, mod func(*Server, *deviceFake)) (*apiEnv, *deviceFake) {
	is := newIssuer(t)
	f := &deviceFake{is: is}
	is.extra = func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		if r.URL.Path != "/oauth/device_authorization" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.clients = append(f.clients, r.PostForm.Get("client_id"))
		if f.refuse || r.PostForm.Get("client_id") != testCLIClient {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			return
		}
		_, _ = w.Write([]byte(`{"device_code":"dc-secret","user_code":"ABCD-EFGH","verification_uri":"https://x/device","expires_in":600,"interval":5}`))
	}
	fv := newFakeVault(t)
	logs := &bytes.Buffer{}
	s := &Server{
		Env:    "dev",
		Auth:   NewAuthenticator(is.config(), is.srv.Client()),
		Vault:  Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		Log:    slog.New(slog.NewJSONHandler(logs, nil)),
		Login:  LoginCheck{HTTP: is.srv.Client()},
		SignIn: SignIn{Issuer: testIssuer, ClientID: testCLIClient},
	}
	if mod != nil {
		mod(s, f)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{is: is, fv: fv, srv: srv, logs: logs}, f
}

func TestLoginCheckClerk(t *testing.T) {
	t.Parallel()
	e, f := newLoginEnv(t, nil)
	code, body := e.call(t, "POST", "/v1/checks/login", e.is.sign("k1", claims(nil)), "")
	if code != 200 || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"dashboard":"off"`) || !strings.Contains(body, `"client":"`+testCLIClient+`"`) || !strings.Contains(body, `"keys":1`) {
		t.Fatalf("check: %d %s", code, body)
	}
	if len(f.clients) != 1 || f.clients[0] != testCLIClient {
		t.Fatalf("device sign-in started for %v", f.clients)
	}
	for _, secret := range []string{"dc-secret", "ABCD-EFGH"} {
		if strings.Contains(body, secret) || strings.Contains(e.logs.String(), secret) {
			t.Fatalf("the device code %s leaked", secret)
		}
	}
	if !strings.Contains(e.logs.String(), `"msg":"check.login"`) {
		t.Fatalf("not logged: %s", e.logs.String())
	}
}

func TestLoginCheckWithDashboard(t *testing.T) {
	t.Parallel()
	ak := newFakeClerkWeb(t)
	ak.is.extra = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/device_authorization" {
			_, _ = w.Write([]byte(`{"device_code":"dc","user_code":"UC"}`))
			return
		}
		ak.serve(w, r)
	}
	s := &Server{Env: "dev", Auth: NewAuthenticator(ak.is.config(), ak.client()), Log: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)),
		Login: LoginCheck{HTTP: ak.client()}, SignIn: SignIn{Issuer: testIssuer, ClientID: testCLIClient},
		UI: UI{Clerk: &Clerk{Issuer: testIssuer, ClientID: testWebClient, Secret: fakeAPIKey, HTTP: ak.client()}}}
	res, f := s.runLoginCheck(t.Context())
	if f != nil || res["dashboard"] != "client "+testWebClient+" accepted" {
		t.Fatalf("with the dashboard: %v %+v", res, f)
	}
	s.UI.Clerk.Secret = "wrong"
	if _, f := s.runLoginCheck(t.Context()); f == nil || f.step != "dashboard" || strings.Contains(f.reason, "wrong") {
		t.Fatalf("a wrong dashboard secret: %+v", f)
	}
}

func TestLoginCheckFailures(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		mod    func(*Server, *deviceFake)
		status int
		step   string
	}{
		"no issuer":        {func(s *Server, _ *deviceFake) { s.SignIn.Issuer = "" }, 409, "config"},
		"no client":        {func(s *Server, _ *deviceFake) { s.SignIn.ClientID = "" }, 409, "config"},
		"discovery down":   {func(s *Server, _ *deviceFake) { s.Login.HTTP = &http.Client{Transport: toServer{"127.0.0.1:1"}} }, 502, "discovery"},
		"device refused":   {func(_ *Server, f *deviceFake) { f.refuse = true }, 502, "device"},
		"wrong cli client": {func(s *Server, _ *deviceFake) { s.SignIn.ClientID = "someone_else" }, 502, "device"},
	}
	for name, tc := range cases {
		e, _ := newLoginEnv(t, tc.mod)
		code, body := e.call(t, "POST", "/v1/checks/login", e.is.sign("k1", claims(nil)), "")
		if code != tc.status || !strings.Contains(body, `"step":"`+tc.step+`"`) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	e, f := newLoginEnv(t, nil)
	if code, _ := e.call(t, "POST", "/v1/checks/login", e.is.sign("k1", claims(outsider)), ""); code != 403 {
		t.Fatalf("outsider: %d", code)
	}
	if code, _ := e.call(t, "GET", "/v1/checks/login", e.is.sign("k1", claims(nil)), ""); code != 405 {
		t.Fatalf("GET: %d", code)
	}
	if len(f.calls) != 0 {
		t.Fatalf("Clerk called for a refused caller: %v", f.calls)
	}
}
