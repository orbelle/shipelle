package loganalytics

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

const ws = "66666666-7777-8888-9999-000000000000"

func fake(t *testing.T, status int, body string, seen *map[string]string) Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/workspaces/"+ws+"/query" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("authorization %q", r.Header.Get("Authorization"))
		}
		if seen != nil {
			_ = json.NewDecoder(r.Body).Decode(seen)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return Client{BaseURL: srv.URL, Tokens: auth.Static("tok"), HTTP: srv.Client()}
}

func TestQuery(t *testing.T) {
	var seen map[string]string
	c := fake(t, 200, `{"tables":[{"name":"PrimaryResult","columns":[{"name":"TimeGenerated","type":"datetime"},{"name":"Log_s","type":"string"}],"rows":[["2026-11-22T07:00:00Z","hello"],["2026-11-22T07:00:01Z",null]]}]}`, &seen)
	rows, err := c.Query(context.Background(), ws, "T | take 2")
	if err != nil {
		t.Fatal(err)
	}
	if seen["query"] != "T | take 2" {
		t.Fatalf("query sent %q", seen["query"])
	}
	if len(rows) != 2 || rows[0]["Log_s"] != "hello" || rows[1]["Log_s"] != nil {
		t.Fatalf("rows %v", rows)
	}
}

func TestQueryNoTable(t *testing.T) {
	c := fake(t, 400, `{"error":{"code":"BadArgumentError","innererror":{"message":"'where' operator: Failed to resolve table or column expression named 'ContainerAppConsoleLogs_CL'"}}}`, nil)
	if _, err := c.Query(context.Background(), ws, "x"); !errors.Is(err, ErrNoLogs) {
		t.Fatalf("missing table: %v", err)
	}
}

func TestQueryErrors(t *testing.T) {
	if _, err := fake(t, 401, "", nil).Query(context.Background(), ws, "x"); !errors.Is(err, auth.ErrSignedOut) {
		t.Fatalf("401: %v", err)
	}
	if _, err := fake(t, 403, "", nil).Query(context.Background(), ws, "x"); err == nil || !strings.Contains(err.Error(), "Log Analytics Reader") {
		t.Fatalf("403: %v", err)
	}
	if _, err := fake(t, 500, "boom", nil).Query(context.Background(), ws, "x"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("500: %v", err)
	}
}

func TestQueryRefusesBadWorkspace(t *testing.T) {
	c := Client{BaseURL: "http://unused", Tokens: auth.Static("tok")}
	for _, w := range []string{"", "../x", ws + "/../../other"} {
		if _, err := c.Query(context.Background(), w, "x"); err == nil {
			t.Fatalf("workspace %q accepted", w)
		}
	}
}
