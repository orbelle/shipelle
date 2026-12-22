package arm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

func TestActionFollowsAsyncResult(t *testing.T) {
	s := azfake.Scope
	var mu sync.Mutex
	polls := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost:
			w.Header().Set("Location", srv.URL+s.ID()+"/providers/Microsoft.ContainerRegistry/registries/r/operationResults/op1?api-version=x")
			w.WriteHeader(http.StatusAccepted)
		case strings.HasSuffix(r.URL.Path, "/operationResults/op1"):
			polls++
			if polls < 2 {
				w.Header().Set("Location", srv.URL+r.URL.Path)
				w.WriteHeader(http.StatusAccepted)
				return
			}
			_, _ = w.Write([]byte(`{"username":"tok"}`))
		}
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()}
	var out struct {
		Username string `json:"username"`
	}
	status, err := c.Action(context.Background(), http.MethodPost, "/providers/Microsoft.ContainerRegistry/registries/r/generateCredentials", "v", map[string]string{}, &out, time.Millisecond, 5)
	if err != nil || status != 200 || out.Username != "tok" || polls != 2 {
		t.Fatalf("action: %d %v %+v polls %d", status, err, out, polls)
	}
}

func TestActionAsyncLocationStaysInScope(t *testing.T) {
	s := azfake.Scope
	for _, loc := range []string{"https://evil.example" + s.ID() + "/x", "/subscriptions/other/resourceGroups/rg/x"} {
		var srv *httptest.Server
		polled := false
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				polled = true
			}
			if strings.HasPrefix(loc, "/") {
				w.Header().Set("Location", srv.URL+loc)
			} else {
				w.Header().Set("Location", loc)
			}
			w.WriteHeader(http.StatusAccepted)
		}))
		c := Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()}
		_, err := c.Action(context.Background(), http.MethodPost, "/providers/x/y", "v", nil, nil, time.Millisecond, 3)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "leaves env dev") || polled {
			t.Errorf("%s: %v polled=%v", loc, err, polled)
		}
	}
}

func TestActionGivesUp(t *testing.T) {
	s := azfake.Scope
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", srv.URL+s.ID()+"/op")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()}
	if _, err := c.Action(context.Background(), http.MethodPost, "/providers/x/y", "v", nil, nil, time.Millisecond, 2); err == nil || !strings.Contains(err.Error(), "has not finished") {
		t.Fatalf("gives up: %v", err)
	}
}
