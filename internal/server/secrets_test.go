package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigFromEnv(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://dev-kv.vault.azure.net/", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	get := func(k string) string { return env[k] }
	c, err := ConfigFromEnv(get)
	if err != nil {
		t.Fatal(err)
	}
	if c.ARMURL != "https://management.azure.com" || c.Subscription != "sub" || c.ClientID != "mi" ||
		c.Addr != ":8080" || c.VaultURL != "https://dev-kv.vault.azure.net" {
		t.Fatalf("config %+v", c)
	}
	env["SHIPELLE_SERVER_ADDR"] = ":9000"
	c, _ = ConfigFromEnv(get)
	if c.Addr != ":9000" {
		t.Fatalf("overrides %+v", c)
	}
	for _, k := range RequiredSettings() {
		saved := env[k]
		env[k] = ""
		if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("missing %s: %v", k, err)
		}
		env[k] = saved
	}
}

func TestConfigNamesEveryMissingSettingAtOnce(t *testing.T) {
	t.Parallel()
	_, err := ConfigFromEnv(func(string) string { return "" })
	if err == nil {
		t.Fatal("an empty environment configured a server")
	}
	want := "required settings not set: " + strings.Join(RequiredSettings(), ", ") + " (each is described in " + SettingsDoc + ")"
	if err.Error() != want {
		t.Fatalf("got  %s\nwant %s", err, want)
	}
}

func TestConfigRefusesSecretsInTheEnvironment(t *testing.T) {
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	get := func(k string) string { return env[k] }
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "none"))
	for _, ok := range []string{"", "postgres://postgres@cache:5432/postgres?sslmode=disable", "host=cache user=postgres dbname=postgres"} {
		env["SHIPELLE_SERVER_CACHE_DSN"] = ok
		if _, err := ConfigFromEnv(get); err != nil {
			t.Errorf("password-less %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"postgres://postgres:hunter2@cache:5432/postgres", "host=cache user=postgres password=hunter2"} {
		env["SHIPELLE_SERVER_CACHE_DSN"] = bad
		_, err := ConfigFromEnv(get)
		if err == nil || !strings.Contains(err.Error(), "carries a password") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	env["SHIPELLE_SERVER_CACHE_DSN"] = "postgres://postgres@cache:5432/postgres"
	t.Setenv("PGPASSWORD", "hunter2")
	if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), "carries a password") {
		t.Errorf("PGPASSWORD: %v", err)
	}
}

func TestConfigEntraSettings(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	get := func(k string) string { return env[k] }
	c, err := ConfigFromEnv(get)
	if err != nil {
		t.Fatal(err)
	}
	if c.EntraClientID != "" || c.EntraTenantID != "" || c.EntraSecret != DefaultEntraSecret || c.GraphURL != DefaultGraphURL {
		t.Fatalf("defaults %+v", c)
	}
	env["SHIPELLE_SERVER_ENTRA_CLIENT_ID"] = " 11111111-2222-3333-4444-555555555555 "
	env["SHIPELLE_SERVER_ENTRA_TENANT_ID"] = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee\n"
	env["SHIPELLE_SERVER_ENTRA_SECRET"] = " dev-signin-secret "
	env["SHIPELLE_SERVER_GRAPH_URL"] = " http://graph.test/ "
	c, err = ConfigFromEnv(get)
	if err != nil {
		t.Fatal(err)
	}
	if c.EntraClientID != "11111111-2222-3333-4444-555555555555" || c.EntraTenantID != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || c.EntraSecret != "dev-signin-secret" || c.GraphURL != "http://graph.test" {
		t.Fatalf("settings %+v", c)
	}
	e := Entra{ClientID: c.EntraClientID, TenantID: c.EntraTenantID, SecretName: c.EntraSecret}
	if !e.configured() {
		t.Fatal("a full registration is not configured")
	}
	for _, bad := range []Entra{{TenantID: c.EntraTenantID, SecretName: "s"}, {ClientID: c.EntraClientID, SecretName: "s"}, {ClientID: "not-a-guid", TenantID: c.EntraTenantID, SecretName: "s"}, {ClientID: c.EntraClientID, TenantID: c.EntraTenantID}} {
		if bad.configured() {
			t.Errorf("configured: %+v", bad)
		}
	}
}

func TestConfigNeedsTheManagedIdentity(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"SHIPELLE_SERVER_VAULT_URL": "https://kv", "SHIPELLE_SERVER_ENV": "dev", "AZURE_CLIENT_ID": "mi",
		"SHIPELLE_SERVER_SUBSCRIPTION": "sub", "SHIPELLE_SERVER_RESOURCE_GROUP": "rg", "SHIPELLE_SERVER_PUBLIC_URL": "https://shipelle.example.com", "SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN": testDomain, "SHIPELLE_SERVER_REGISTRY": testRegistry, "SHIPELLE_SERVER_STORAGE_ACCOUNT": testStorageAccount, "SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX": testAudiencePrefix,
	}
	get := func(k string) string { return env[k] }
	if _, err := ConfigFromEnv(get); err != nil {
		t.Fatalf("with every required setting: %v", err)
	}
	delete(env, "AZURE_CLIENT_ID")
	if _, err := ConfigFromEnv(get); err == nil || !strings.Contains(err.Error(), "AZURE_CLIENT_ID") {
		t.Fatalf("managed identity still required: %v", err)
	}
}

func request(tok string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/apps/web/secrets", nil)
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	return r
}

func TestAuth(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	a := NewAuthenticator(is.config(), is.srv.Client())
	caller, err := a.Check(request(is.sign("k1", claims(nil))))
	if err != nil || caller.Name != "dev@example.com" || !caller.Developer {
		t.Fatalf("valid token: %v %+v", err, caller)
	}
	cases := map[string]struct {
		tok    string
		status int
	}{
		"no bearer": {"", 401},
		"garbage":   {"not.a.token", 401},
		"wrong key": {is.sign("k-unknown", claims(nil)), 401},
		"outsider":  {is.sign("k1", claims(outsider)), 403},
	}
	for name, tc := range cases {
		_, err := a.Check(request(tc.tok))
		var ae *AuthError
		if !errors.As(err, &ae) || ae.Status != tc.status {
			t.Errorf("%s: want %d, got %v", name, tc.status, err)
		}
	}
	if _, err := a.Check(request("")); err == nil || !strings.Contains(err.Error(), "shipelle login") {
		t.Fatalf("no-token message: %v", err)
	}
}

func TestJWKSRefreshOnUnknownKid(t *testing.T) {
	t.Parallel()
	is := newIssuer(t)
	a := NewAuthenticator(is.config(), is.srv.Client())
	if _, err := a.Check(request(is.sign("k1", claims(nil)))); err != nil {
		t.Fatal(err)
	}
	a.keys.mu.Lock()
	a.keys.minRefresh = time.Hour
	a.keys.mu.Unlock()
	is.addKey("k2")
	rotated := is.sign("k2", claims(nil))
	if _, err := a.Check(request(rotated)); err == nil {
		t.Fatal("refetched inside the rate limit")
	}
	hits := is.hits
	a.keys.mu.Lock()
	a.keys.fetched = time.Now().Add(-2 * time.Hour)
	a.keys.mu.Unlock()
	if _, err := a.Check(request(rotated)); err != nil {
		t.Fatalf("rotated key not picked up: %v", err)
	}
	if is.hits != hits+1 {
		t.Fatalf("hits %d -> %d", hits, is.hits)
	}
}

func TestVault(t *testing.T) {
	t.Parallel()
	fv := newFakeVault(t)
	v := Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond}
	ctx := context.Background()
	for _, n := range []string{"web--a", "web--b", "web--c", "api--x"} {
		if err := v.Set(ctx, n, "v-"+n); err != nil {
			t.Fatal(err)
		}
	}
	names, err := v.List(ctx, "web--")
	if err != nil || strings.Join(names, ",") != "web--a,web--b,web--c" {
		t.Fatalf("list across pages: %v %v", names, err)
	}
	if got, err := v.Get(ctx, "web--a"); err != nil || got != "v-web--a" {
		t.Fatalf("get: %q %v", got, err)
	}
	if _, err := v.Get(ctx, "web--zzz"); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if err := v.Delete(ctx, "web--b"); err != nil {
		t.Fatal(err)
	}
	if err := v.Delete(ctx, "web--b"); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if err := v.Set(ctx, "web--b", "new"); err != nil {
		t.Fatalf("set after soft delete: %v", err)
	}
	if got, _ := fv.value("web--b"); got != "new" {
		t.Fatalf("recovered then set: %q", got)
	}
	for _, tok := range fv.tokens {
		if tok != "Bearer vault-tok" {
			t.Fatalf("token %q", tok)
		}
	}
	fv.foreignNext = true
	if _, err := v.List(ctx, "web--"); err == nil || !strings.Contains(err.Error(), "leaves the vault") {
		t.Fatalf("foreign nextLink: %v", err)
	}
}

func TestVaultListFollowsKeyVaultNextLink(t *testing.T) {
	t.Parallel()
	fv := newFakeVault(t)
	fv.pageSize = 1
	v := Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond}
	ctx := context.Background()
	for _, n := range []string{"web--a", "web--b", "web--c", "api--x"} {
		if err := v.Set(ctx, n, "v-"+n); err != nil {
			t.Fatal(err)
		}
	}
	names, err := v.List(ctx, "web--")
	if err != nil || strings.Join(names, ",") != "web--a,web--b,web--c" {
		t.Fatalf("list across four pages with :443 nextLinks: %v %v", names, err)
	}
	for _, base := range []string{"https://" + fakeVaultHost + ":8443", "http://" + fakeVaultHost, "https://" + fakeVaultHost + ":443@evil.example", "https://evil.example"} {
		fv.nextBase = base
		if _, err := v.List(ctx, "web--"); err == nil || !strings.Contains(err.Error(), "leaves the vault") {
			t.Fatalf("nextLink on %s: %v", base, err)
		}
	}
}

type apiEnv struct {
	s    *Server
	is   *issuer
	fv   *fakeVault
	srv  *httptest.Server
	logs *bytes.Buffer
}

func newAPI(t *testing.T) *apiEnv {
	is := newIssuer(t)
	fv := newFakeVault(t)
	logs := &bytes.Buffer{}
	s := &Server{
		Env:   "dev",
		Auth:  NewAuthenticator(is.config(), is.srv.Client()),
		Vault: Vault{URL: fv.URL(), Tokens: staticTokens("vault-tok"), HTTP: fv.Client(), RecoverWait: time.Millisecond},
		Log:   slog.New(slog.NewJSONHandler(logs, nil)),
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &apiEnv{is: is, fv: fv, srv: srv, logs: logs}
}

func (e *apiEnv) call(t *testing.T, method, path, tok, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header.Set(ClientHeader, "v1.0.0")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return resp.StatusCode, b.String()
}

func TestHealthz(t *testing.T) {
	t.Parallel()
	e := newAPI(t)
	if code, body := e.call(t, "GET", "/healthz", "", ""); code != 200 || !strings.Contains(body, "ok") {
		t.Fatalf("healthz: %d %s", code, body)
	}
	if code, _ := e.call(t, "GET", "/v1/apps/web/secrets", "", ""); code != 401 {
		t.Fatalf("unauthenticated list: %d", code)
	}
}

func TestAPI(t *testing.T) {
	t.Parallel()
	e := newAPI(t)
	tok := e.is.sign("k1", claims(nil))
	if code, _ := e.call(t, "PUT", "/v1/apps/web/secrets/db-password", tok, `{"value":"s3cret"}`); code != 204 {
		t.Fatalf("put: %d", code)
	}
	if code, _ := e.call(t, "PUT", "/v1/apps/web/secrets/api-key", tok, `{"value":"k"}`); code != 204 {
		t.Fatal("put 2")
	}
	if code, _ := e.call(t, "PUT", "/v1/apps/api/secrets/other", tok, `{"value":"o"}`); code != 204 {
		t.Fatal("put 3")
	}
	if got, ok := e.fv.value("web--db-password"); !ok || got != "s3cret" {
		t.Fatalf("vault name/value: %q %v", got, ok)
	}
	code, body := e.call(t, "GET", "/v1/apps/web/secrets", tok, "")
	if code != 200 || !strings.Contains(body, `"names":["api-key","db-password"]`) || strings.Contains(body, "s3cret") || strings.Contains(body, "other") {
		t.Fatalf("list: %d %s", code, body)
	}
	code, body = e.call(t, "GET", "/v1/apps/web/secrets/db-password", tok, "")
	if code != 200 || !strings.Contains(body, `"value":"s3cret"`) {
		t.Fatalf("get: %d %s", code, body)
	}
	if code, _ := e.call(t, "GET", "/v1/apps/web/secrets/nope", tok, ""); code != 404 {
		t.Fatalf("get missing: %d", code)
	}
	if code, _ := e.call(t, "GET", "/v1/apps/web/secrets/db-password", "", ""); code != 401 {
		t.Fatal("get without token")
	}
	if code, _ := e.call(t, "DELETE", "/v1/apps/web/secrets/api-key", tok, ""); code != 204 {
		t.Fatal("delete")
	}
	if code, _ := e.call(t, "DELETE", "/v1/apps/web/secrets/api-key", tok, ""); code != 404 {
		t.Fatal("delete again")
	}
	for _, p := range []string{"/v1/apps/Web/secrets/x", "/v1/apps/web/secrets/DB_PASSWORD", "/v1/apps/a--b/secrets/x", "/v1/apps/web/secrets/b--c"} {
		if code, _ := e.call(t, "PUT", p, tok, `{"value":"v"}`); code != 400 {
			t.Errorf("%s: %d", p, code)
		}
	}
	for _, b := range []string{"", "{}", `{"value":""}`, `{"value":"` + strings.Repeat("x", maxValue+1) + `"}`} {
		if code, _ := e.call(t, "PUT", "/v1/apps/web/secrets/x", tok, b); code != 400 {
			t.Errorf("body %.20q: %d", b, code)
		}
	}
	outsider := e.is.sign("k1", claims(outsider))
	if code, _ := e.call(t, "PUT", "/v1/apps/web/secrets/x", outsider, `{"value":"v"}`); code != 403 {
		t.Fatal("outsider")
	}
	if code, _ := e.call(t, "GET", "/v1/apps/web/secrets", "", ""); code != 401 {
		t.Fatal("unauthenticated")
	}
}

func TestAuditNeverLogsValue(t *testing.T) {
	t.Parallel()
	e := newAPI(t)
	tok := e.is.sign("k1", claims(nil))
	e.call(t, "PUT", "/v1/apps/web/secrets/db-password", tok, `{"value":"do-not-log-me"}`)
	e.call(t, "GET", "/v1/apps/web/secrets/db-password", tok, "")
	e.call(t, "DELETE", "/v1/apps/web/secrets/db-password", tok, "")
	logs := e.logs.String()
	for _, want := range []string{`"msg":"secret.set"`, `"msg":"secret.read"`, `"msg":"secret.unset"`, `"caller":"dev@example.com"`, `"app":"web"`, `"name":"db-password"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("audit log has no %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "do-not-log-me") {
		t.Fatal("value logged")
	}
}

func TestManagedIdentityToken(t *testing.T) {
	var gotResource, gotClient, gotHeader string
	mi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotResource = r.URL.Query().Get("resource")
		gotClient = r.URL.Query().Get("client_id")
		gotHeader = r.Header.Get("X-IDENTITY-HEADER")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"mi-vault-token","expires_on":"` + itoa(int(time.Now().Add(time.Hour).Unix())) + `","resource":"https://vault.azure.net","token_type":"Bearer"}`))
	}))
	defer mi.Close()
	t.Setenv("IDENTITY_ENDPOINT", mi.URL)
	t.Setenv("IDENTITY_HEADER", "header-secret")
	ts, err := VaultTokens(Config{ClientID: "mi-client-id"})
	if err != nil {
		t.Fatal(err)
	}
	fv := newFakeVault(t)
	v := Vault{URL: fv.URL(), Tokens: ts, HTTP: fv.Client()}
	if err := v.Set(context.Background(), "web--x", "v"); err != nil {
		t.Fatal(err)
	}
	if gotResource != "https://vault.azure.net" || gotClient != "mi-client-id" || gotHeader != "header-secret" {
		t.Fatalf("managed identity request: resource %q client %q header %q", gotResource, gotClient, gotHeader)
	}
	if fv.tokens[0] != "Bearer mi-vault-token" {
		t.Fatalf("vault saw %q", fv.tokens[0])
	}
}
