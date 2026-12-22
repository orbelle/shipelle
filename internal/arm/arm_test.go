package arm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

type failing struct{}

func (failing) Token(context.Context) (string, error) { return "", auth.ErrSignedOut }

func server(t *testing.T, status int, body string, paths *[]string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("authorization %q", r.Header.Get("Authorization"))
		}
		if r.URL.Query().Get("api-version") != "2021-04-01" {
			t.Errorf("api-version %q", r.URL.RawQuery)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func client(srv *httptest.Server, ts auth.TokenSource) Client {
	s := azfake.Scope
	return Client{BaseURL: srv.URL, Scope: s, Tokens: ts, HTTP: srv.Client()}
}

func TestGetDecodes(t *testing.T) {
	var paths []string
	srv := server(t, 200, `{"name":"dev-rg"}`, &paths)
	var out struct{ Name string }
	if err := client(srv, auth.Static("tok")).Get(context.Background(), "", "2021-04-01", &out); err != nil {
		t.Fatal(err)
	}
	s := azfake.Scope
	if out.Name != "dev-rg" || len(paths) != 1 || paths[0] != s.ID() {
		t.Fatalf("out %+v, paths %v", out, paths)
	}
}

func TestGetStatuses(t *testing.T) {
	cases := map[int]string{401: "shipelle login", 403: "no access", 404: "not found", 500: "500"}
	for status, want := range cases {
		var paths []string
		srv := server(t, status, "boom", &paths)
		var out any
		err := client(srv, auth.Static("tok")).Get(context.Background(), "", "2021-04-01", &out)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%d: %v", status, err)
		}
		if status == 401 && !errors.Is(err, auth.ErrSignedOut) {
			t.Fatalf("401 is not ErrSignedOut: %v", err)
		}
	}
}

func TestGetRefusesOutOfScopeAndSignedOut(t *testing.T) {
	var paths []string
	srv := server(t, 200, "{}", &paths)
	var out any
	if err := client(srv, auth.Static("tok")).Get(context.Background(), "/../../other", "2021-04-01", &out); err == nil {
		t.Fatal("out-of-scope path accepted")
	}
	if err := client(srv, failing{}).Get(context.Background(), "", "2021-04-01", &out); !errors.Is(err, auth.ErrSignedOut) {
		t.Fatalf("signed out: %v", err)
	}
	if len(paths) != 0 {
		t.Fatalf("requests made: %v", paths)
	}
}
