package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/client"
)

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "shipelle-cli-test")
	if err != nil {
		panic(err)
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "SHIPELLE_") {
			_ = os.Unsetenv(name)
		}
	}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		_ = os.Setenv(name, home)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func newNamedHealthServer(h http.Handler) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Header.Get("Authorization") == "" {
			_, _ = w.Write([]byte(`{"status":"ok","env":"dev"}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") && r.Header.Get(client.ClientHeader) != Version {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"the call does not carry the mark of shipelle"}`))
			return
		}
		h.ServeHTTP(w, r)
	}))
}
