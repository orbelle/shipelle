package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func get(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func TestHealthz(t *testing.T) {
	if code, body := get(t, handler("/nope"), "/healthz"); code != 200 || body != "ok\n" {
		t.Fatalf("%d %q", code, body)
	}
}

func TestGreetingMountedNeverShown(t *testing.T) {
	f := filepath.Join(t.TempDir(), "greeting")
	if err := os.WriteFile(f, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := get(t, handler(f), "/")
	if code != 200 || !strings.Contains(body, "is mounted") || !strings.Contains(body, "(6 bytes)") || strings.Contains(body, "s3cret") {
		t.Fatalf("%d %q", code, body)
	}
}

func TestNoGreeting(t *testing.T) {
	code, body := get(t, handler(filepath.Join(t.TempDir(), "greeting")), "/")
	if code != 200 || !strings.Contains(body, "no greeting") {
		t.Fatalf("%d %q", code, body)
	}
	if code, _ := get(t, handler("/nope"), "/other"); code != 404 {
		t.Fatalf("other path: %d", code)
	}
}

type recorded struct {
	path, query, auth, idHeader string
}

func fakeDataAndIdentity(t *testing.T) (*httptest.Server, *[]recorded) {
	t.Helper()
	seen := &[]recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, recorded{r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("X-IDENTITY-HEADER")})
		switch r.URL.Path {
		case "/identity":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"mi-token"}`))
		case "/whoami":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"app":"hello"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDataLocallySendsNoToken(t *testing.T) {
	srv, seen := fakeDataAndIdentity(t)
	h := handlerWith("/nope", srv.Client(), envOf(map[string]string{"DATA_URL": srv.URL + "/"}))
	code, body := get(t, h, "/data")
	if code != 200 || body != `{"app":"hello"}` {
		t.Fatalf("%d %q", code, body)
	}
	if len(*seen) != 1 || (*seen)[0].path != "/whoami" || (*seen)[0].query != "dataset=orders" || (*seen)[0].auth != "" {
		t.Fatalf("calls %+v", *seen)
	}
}

func TestDataInAnEnvironmentSendsItsManagedIdentityToken(t *testing.T) {
	srv, seen := fakeDataAndIdentity(t)
	h := handlerWith("/nope", srv.Client(), envOf(map[string]string{
		"DATA_URL": srv.URL, "DATA_AUDIENCE": "api://t/dev-data-api", "DATA_SET": "products",
		"IDENTITY_ENDPOINT": srv.URL + "/identity", "IDENTITY_HEADER": "id-header",
	}))
	if code, body := get(t, h, "/data"); code != 200 || body != `{"app":"hello"}` {
		t.Fatalf("%d %q", code, body)
	}
	if len(*seen) != 2 || (*seen)[0].path != "/identity" || (*seen)[0].idHeader != "id-header" || !strings.Contains((*seen)[0].query, "resource=api%3A%2F%2Ft%2Fdev-data-api") {
		t.Fatalf("identity call %+v", *seen)
	}
	if (*seen)[1].auth != "Bearer mi-token" || (*seen)[1].query != "dataset=products" {
		t.Fatalf("data call %+v", (*seen)[1])
	}
}

func TestDataNotAttached(t *testing.T) {
	if code, body := get(t, handlerWith("/nope", http.DefaultClient, envOf(nil)), "/data"); code != 503 || !strings.Contains(body, "shipelle proxy data-api --as hello") {
		t.Fatalf("%d %q", code, body)
	}
	srv, _ := fakeDataAndIdentity(t)
	h := handlerWith("/nope", srv.Client(), envOf(map[string]string{"DATA_URL": srv.URL, "IDENTITY_ENDPOINT": srv.URL + "/identity"}))
	if code, body := get(t, h, "/data"); code != 502 || !strings.Contains(body, "no DATA_AUDIENCE") {
		t.Fatalf("%d %q", code, body)
	}
}
