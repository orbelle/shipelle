package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	shortRead  = 2 * time.Second
	shortWrite = 2 * time.Second
	slowAzure  = 3 * time.Second
)

func withTimeouts(t *testing.T, h http.Handler) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	closed := make(chan struct{}, 16)
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = shortRead, shortWrite
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateClosed {
			closed <- struct{}{}
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, closed
}

func delayFirst(azure *httptest.Server) {
	next := azure.Config.Handler
	var once sync.Once
	azure.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { time.Sleep(slowAzure) })
		next.ServeHTTP(w, r)
	})
}

func TestSlowAzureStillGetsItsAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, path, body, want string
		api                    func(*testing.T) (*apiEnv, *httptest.Server)
	}{
		{"deploy", "/v1/apps/hello/deploy", deployBody(helloTOML, "v1"), `"created":true`, func(t *testing.T) (*apiEnv, *httptest.Server) {
			e, az := newDeployAPI(t, "shipelle")
			return e, az.Server
		}},
		{"create", "/v1/apps/hello/create", "", `"deployed":false`, func(t *testing.T) (*apiEnv, *httptest.Server) {
			e, az := newRegistryAPI(t, testRegistry)
			return e, az.Server
		}},
		{"rollback", "/v1/apps/hello/rollback", `{"failed":"hello--r3"}`, `"serving":"hello--r2"`, func(t *testing.T) (*apiEnv, *httptest.Server) {
			e, az := rollbackAPI(t, rollbackAppJSON, revisionsJSON(revR0, revR1, revR2, revR3))
			return e, az.Server
		}},
		{"scale", "/v1/apps/web/scale", `{"min":0,"max":3}`, `"max":3`, func(t *testing.T) (*apiEnv, *httptest.Server) {
			e, fa := newOperateAPI(t)
			return e, fa.srv
		}},
		{"redis attach", "/v1/apps/web/redis", "", `"keyPrefix":"web:"`, func(t *testing.T) (*apiEnv, *httptest.Server) {
			e, az, _ := newRedisAPI(t)
			return e, az.Server
		}},
		{"release", "/v1/release", `{"tag":"v0.1.40"}`, `"tag":"v0.1.40"`, func(t *testing.T) (*apiEnv, *httptest.Server) {
			e, fa := newReleaseAPI(t, newFakeACR(t, "shipelle:v0.1.40"))
			return e, fa.srv
		}},
	} {
		e, azure := c.api(t)
		delayFirst(azure)
		e.srv, _ = withTimeouts(t, e.srv.Config.Handler)
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			code, body := e.call(t, "POST", c.path, e.is.sign("k1", claims(nil)), c.body)
			if code != http.StatusOK || !strings.Contains(body, c.want) {
				t.Fatalf("%s: %d %s", c.name, code, body)
			}
		})
	}
}

func TestDashboardScaleOutlivesTheTimeouts(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	e.srv, _ = withTimeouts(t, e.srv.Config.Handler)
	delayFirst(e.az.Server)
	r := e.do(t, "POST", "/apps/web/scale", []*http.Cookie{c}, url.Values{"csrf": {csrf}, "min": {"1"}, "max": {"3"}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/apps/web?done=scale" {
		t.Fatalf("slow scale: %d %s", r.code, r.body)
	}
}

func TestReadEndsWhenTheClientStopsReading(t *testing.T) {
	t.Parallel()
	dist, _ := newDist(t)
	if err := os.Truncate(filepath.Join(dist, distNames[0]), 64<<20); err != nil {
		t.Fatal(err)
	}
	srv, closed := withTimeouts(t, newDownloadServer(t, dist).Config.Handler)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /download/%s HTTP/1.1\r\nHost: shipelle\r\n\r\n", distNames[0])
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the server holds a connection whose client stopped reading")
	}
	got, _ := io.ReadAll(conn)
	if !strings.HasPrefix(string(got), "HTTP/1.1 200") || len(got) >= 64<<20 {
		t.Fatalf("the read was not cut short: %d bytes, %.200s", len(got), got)
	}
}
