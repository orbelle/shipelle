package arm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/azfake"
)

func TestArmDo(t *testing.T) {
	var method, path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		switch r.Method {
		case http.MethodPatch:
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"ok":true}`))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	s := azfake.Scope
	c := Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()}
	ctx := context.Background()
	status, err := c.Do(ctx, http.MethodPatch, "/providers/Microsoft.App/containerApps/web", "2024-03-01", map[string]int{"x": 1}, nil)
	if err != nil || status != 202 || method != "PATCH" || path != s.ID()+"/providers/Microsoft.App/containerApps/web" || body != `{"x":1}` {
		t.Fatalf("patch: %d %v %s %s %s", status, err, method, path, body)
	}
	var out struct {
		OK bool `json:"ok"`
	}
	if status, err := c.Do(ctx, http.MethodPost, "/providers/Microsoft.App/containerApps/web/stop", "2024-03-01", nil, &out); err != nil || status != 200 || !out.OK || body != "" {
		t.Fatalf("post: %d %v %v", status, err, out)
	}
	if status, err := c.Do(ctx, http.MethodDelete, "/providers/Microsoft.App/containerApps/web", "2024-03-01", nil, &out); err != nil || status != 204 {
		t.Fatalf("delete: %d %v", status, err)
	}
	for _, rel := range []string{"/../../other", "providers/x", "/x?y=1"} {
		if _, err := c.Do(ctx, http.MethodDelete, rel, "v", nil, nil); err == nil {
			t.Errorf("%q accepted", rel)
		}
	}
}

func TestARefusalKeepsItsCodeAndFieldsWhenItIsLong(t *testing.T) {
	long := strings.Repeat("x", 2000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errors":{"B":["` + long + `"],"A":"no"},"error":{"message":"` + long + `","code":"Bad"}}`))
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL, Scope: azfake.Scope, Tokens: auth.Static("tok"), HTTP: srv.Client()}
	_, err := c.Do(context.Background(), http.MethodPost, "/providers/x/y", "v", nil, nil)
	var se *StatusError
	if !errors.As(err, &se) || se.Code != "Bad" || strings.Join(se.Fields, " ") != "A B" || len(se.Body) != 512 {
		t.Fatalf("%#v", err)
	}
}

func TestArmStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"ErrorGeneratingAuthToken","message":"try later"}}`))
	}))
	defer srv.Close()
	s := azfake.Scope
	c := Client{BaseURL: srv.URL, Scope: s, Tokens: auth.Static("tok"), HTTP: srv.Client()}
	_, err := c.Do(context.Background(), http.MethodPost, "/providers/Microsoft.App/containerApps/web/getAuthToken", "2024-03-01", nil, nil)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != 409 || se.Code != "ErrorGeneratingAuthToken" {
		t.Fatalf("status error: %#v", err)
	}
	want := "POST " + s.ID() + "/providers/Microsoft.App/containerApps/web/getAuthToken: 409 Conflict: " + `{"error":{"code":"ErrorGeneratingAuthToken","message":"try later"}}`
	if err.Error() != want {
		t.Fatalf("text %q, want %q", err.Error(), want)
	}
}
