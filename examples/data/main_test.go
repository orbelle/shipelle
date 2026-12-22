package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

type recorded struct {
	path, query, auth, idHeader string
}

func fakeDataService(t *testing.T) (*httptest.Server, *[]recorded) {
	t.Helper()
	seen := &[]recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, recorded{r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("X-IDENTITY-HEADER")})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/identity":
			_, _ = w.Write([]byte(`{"access_token":"mi-token"}`))
		case r.URL.Path == "/orders":
			_, _ = w.Write([]byte(`{"orders":[{"id":"order-1"}],"total":1}`))
		case r.URL.Path == "/products" && r.URL.Query().Get("q") == "refused":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("app data-example is not attached to data set products"))
		case r.URL.Path == "/products":
			_, _ = w.Write([]byte(`{"products":[],"total":0}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func get(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func TestHealthz(t *testing.T) {
	if code, body := get(t, handler(http.DefaultClient, envOf(nil)), "/healthz"); code != 200 || body != "ok\n" {
		t.Fatalf("%d %q", code, body)
	}
}

func TestEachRouteCallsItsDataSet(t *testing.T) {
	srv, seen := fakeDataService(t)
	h := handler(srv.Client(), envOf(map[string]string{"DATA_URL": srv.URL + "/"}))
	cases := []struct {
		path, wantPath string
		wantQuery      url.Values
		wantBody       string
	}{
		{"/orders", "/orders", url.Values{"per_page": {"10"}}, `"total":1`},
		{"/orders?per_page=3", "/orders", url.Values{"per_page": {"3"}}, `"orders"`},
		{"/orders?per_page=500", "/orders", url.Values{"per_page": {"10"}}, `"orders"`},
		{"/products?q=chair", "/products", url.Values{"q": {"chair"}}, `"products"`},
		{"/products?q=oak+table", "/products", url.Values{"q": {"oak table"}}, `"products"`},
		{"/products?q=refused", "/products", url.Values{"q": {"refused"}}, "not attached"},
	}
	for _, c := range cases {
		*seen = nil
		code, body := get(t, h, c.path)
		if !strings.Contains(body, c.wantBody) {
			t.Errorf("%s: %d %q", c.path, code, body)
		}
		if len(*seen) != 1 || (*seen)[0].path != c.wantPath || (*seen)[0].query != c.wantQuery.Encode() || (*seen)[0].auth != "" {
			t.Errorf("%s: calls %+v", c.path, *seen)
		}
	}
	*seen = nil
	if code, _ := get(t, h, "/products?q=refused"); code != http.StatusForbidden {
		t.Errorf("the data service's status is not passed through: %d", code)
	}
}

func TestRefusedBeforeCallingTheService(t *testing.T) {
	srv, seen := fakeDataService(t)
	h := handler(srv.Client(), envOf(map[string]string{"DATA_URL": srv.URL}))
	for path, want := range map[string]string{
		"/products":     "q is required",
		"/products?q=":  "q is required",
		"/products?q=+": "q is required",
	} {
		if code, body := get(t, h, path); code != http.StatusBadRequest || !strings.Contains(body, want) {
			t.Errorf("%s: %d %q", path, code, body)
		}
	}
	if len(*seen) != 0 {
		t.Fatalf("refused requests reached the data service: %+v", *seen)
	}
}

func TestInAnEnvironmentSendsItsManagedIdentityToken(t *testing.T) {
	srv, seen := fakeDataService(t)
	h := handler(srv.Client(), envOf(map[string]string{
		"DATA_URL": srv.URL, "DATA_AUDIENCE": "api://t/dev-data-api",
		"IDENTITY_ENDPOINT": srv.URL + "/identity", "IDENTITY_HEADER": "id-header",
	}))
	if code, body := get(t, h, "/orders"); code != 200 || !strings.Contains(body, "order-1") {
		t.Fatalf("%d %q", code, body)
	}
	if len(*seen) != 2 || (*seen)[0].path != "/identity" || (*seen)[0].idHeader != "id-header" || !strings.Contains((*seen)[0].query, "resource=api%3A%2F%2Ft%2Fdev-data-api") {
		t.Fatalf("identity call %+v", *seen)
	}
	if (*seen)[1].path != "/orders" || (*seen)[1].auth != "Bearer mi-token" {
		t.Fatalf("data call %+v", (*seen)[1])
	}
}

func TestNotAttached(t *testing.T) {
	if code, body := get(t, handler(http.DefaultClient, envOf(nil)), "/orders"); code != 503 || !strings.Contains(body, "shipelle data attach") || !strings.Contains(body, "shipelle proxy data-api --as data-example") {
		t.Fatalf("%d %q", code, body)
	}
	srv, _ := fakeDataService(t)
	h := handler(srv.Client(), envOf(map[string]string{"DATA_URL": srv.URL, "IDENTITY_ENDPOINT": srv.URL + "/identity"}))
	if code, body := get(t, h, "/orders"); code != 502 || !strings.Contains(body, "no DATA_AUDIENCE") {
		t.Fatalf("%d %q", code, body)
	}
}

func TestNoProviderKey(t *testing.T) {
	for _, f := range []string{"main.go", "deploy/app.toml", "Dockerfile"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ToLower(string(b))
		for _, banned := range []string{"password", "api_key", "apikey", "client_secret", "secrets ="} {
			if strings.Contains(text, banned) {
				t.Errorf("%s names %q: the app reads data through DATA_URL and holds no provider key", f, banned)
			}
		}
	}
}

func TestImageCarriesTheCABundle(t *testing.T) {
	text, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(text), "\n")
	last := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "FROM ") {
			last = i
		}
	}
	for _, line := range lines[last+1:] {
		if strings.Contains(line, "COPY") && strings.HasSuffix(strings.TrimSpace(line), "/etc/ssl/certs/ca-certificates.crt") {
			return
		}
	}
	t.Fatal("the final image stage has no CA bundle, so HTTPS calls to the data service fail")
}
