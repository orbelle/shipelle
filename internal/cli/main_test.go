package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/client"
)

var userEnv = os.Environ()

func goCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Env = userEnv
	return cmd
}

func TestMain(m *testing.M) {
	home := filepath.Join(os.DevNull, "home")
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "SHIPELLE_") {
			_ = os.Unsetenv(name)
		}
	}
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		_ = os.Setenv(name, home)
	}
	os.Exit(m.Run())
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
