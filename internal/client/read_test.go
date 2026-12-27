package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/databases"
)

func readServer(t *testing.T, routes map[string]string, got *[]string) Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = append(*got, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"app nope not found in env dev"}`))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return Client{URL: srv.URL, Tokens: auth.Static("tok"), HTTP: srv.Client()}
}

func TestReadMethods(t *testing.T) {
	var got []string
	c := readServer(t, map[string]string{
		"/v1/env":           `{"env":"dev","account":"dev@example.com","subscription":"sub","resourceGroup":"rg","location":"westeurope"}`,
		"/v1/apps":          `{"env":"dev","apps":[{"name":"web","replicas":2,"status":"Running"}]}`,
		"/v1/apps/web":      `{"env":"dev","app":{"name":"web","revisions":[{"name":"web--r2","traffic":100}]}}`,
		"/v1/apps/web/logs": `{"env":"dev","app":"web","lines":[{"time":"2026-11-22T07:00:01Z","line":"hi"}]}`,
		"/v1/databases":     `{"env":"dev","servers":1,"databases":[{"server":"s","name":"orders"}]}`,
	}, &got)
	ctx := context.Background()
	if e, err := c.Env(ctx); err != nil || e.Location != "westeurope" || e.Account != "dev@example.com" {
		t.Fatalf("env: %+v %v", e, err)
	}
	if list, err := c.Apps(ctx); err != nil || len(list.Apps) != 1 || list.Apps[0].Replicas != 2 || list.Apps[0].Status != "Running" {
		t.Fatalf("apps: %+v %v", list, err)
	}
	if st, err := c.Status(ctx, "web"); err != nil || st.Name != "web" || len(st.Revisions) != 1 || st.Revisions[0].Traffic != 100 {
		t.Fatalf("status: %+v %v", st, err)
	}
	after := time.Date(2026, 11, 22, 7, 0, 0, 500, time.FixedZone("x", 3600))
	if lines, err := c.Logs(ctx, "web", after, 20); err != nil || len(lines) != 1 || lines[0].Line != "hi" {
		t.Fatalf("logs: %+v %v", lines, err)
	}
	if n, dbs, err := c.Databases(ctx); err != nil || n != 1 || len(dbs) != 1 || dbs[0].Name != "orders" {
		t.Fatalf("databases: %d %+v %v", n, dbs, err)
	}
	want := []string{
		"GET /v1/env Bearer tok",
		"GET /v1/apps Bearer tok",
		"GET /v1/apps/web Bearer tok",
		"GET /v1/apps/web/logs?after=2026-11-22T06%3A00%3A00.0000005Z&limit=20 Bearer tok",
		"GET /v1/databases Bearer tok",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests\n%s", strings.Join(got, "\n"))
	}
	if _, err := c.Status(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing app: %v", err)
	}
	if _, err := c.Status(ctx, "../x"); err == nil || len(got) != 6 {
		t.Fatalf("bad name reached the server: %v %v", err, got)
	}
}

func TestReadMethodsEmptyAndRefused(t *testing.T) {
	var got []string
	c := readServer(t, map[string]string{"/v1/apps": `{"apps":null}`, "/v1/databases": `{"servers":0,"databases":null}`}, &got)
	if list, err := c.Apps(context.Background()); err != nil || list.Apps == nil || len(list.Apps) != 0 {
		t.Fatalf("empty apps: %v %v", list, err)
	}
	if n, dbs, err := c.Databases(context.Background()); err != nil || n != 0 || dbs == nil || len(dbs) != 0 {
		t.Fatalf("empty databases: %d %v %v", n, dbs, err)
	}
	var seenErr []seen
	bad := server(t, 401, `{"error":"token expired"}`, &seenErr)
	if _, err := bad.Apps(context.Background()); !errors.Is(err, auth.ErrSignedOut) {
		t.Fatalf("401: %v", err)
	}
	garbled := server(t, 200, `not json`, &seenErr)
	if _, _, err := garbled.Databases(context.Background()); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("garbled: %v", err)
	}
}

func roundTrip(t *testing.T, in, out any) {
	t.Helper()
	a, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(a, out); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if string(a) != string(b) {
		t.Fatalf("wire type drifted from %T:\n%s\n%s", in, a, b)
	}
}

func TestWireTypesMatch(t *testing.T) {
	at := time.Date(2026, 11, 22, 6, 0, 0, 0, time.UTC)
	roundTrip(t, apps.App{Name: "web", Image: "i", Revision: "r", Health: "Healthy", Replicas: 2, URL: "u", Access: "private", Status: "Running"}, &App{})
	roundTrip(t, apps.Status{Name: "web", Image: "i", URL: "u", Access: "public", LastDeploy: at, Revisions: []apps.Revision{{Name: "r", Active: true, Traffic: 90, Health: "h", State: "s", Replicas: 1, Created: at}}}, &Status{})
	roundTrip(t, apps.Line{Time: at, Revision: "r", Stream: "stdout", Line: "l"}, &Line{})
	roundTrip(t, databases.Database{Server: "s", Name: "n", Charset: "UTF8", Collation: "c"}, &Database{})
}
