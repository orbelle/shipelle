package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

type seen struct {
	method, path, auth, body string
}

func server(t *testing.T, status int, reply string, got *[]seen) Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*got = append(*got, seen{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(b)})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return Client{URL: srv.URL, Tokens: auth.Static("tok"), HTTP: srv.Client()}
}

func TestClientList(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","app":"web","names":["a","b"]}`, &got)
	names, err := c.List(context.Background(), "web")
	if err != nil || strings.Join(names, ",") != "a,b" {
		t.Fatalf("list: %v %v", names, err)
	}
	if got[0].method != "GET" || got[0].path != "/v1/apps/web/secrets" || got[0].auth != "Bearer tok" {
		t.Fatalf("request %+v", got[0])
	}
	empty := server(t, 200, `{"names":null}`, &got)
	if names, err := empty.List(context.Background(), "web"); err != nil || names == nil || len(names) != 0 {
		t.Fatalf("empty list: %v %v", names, err)
	}
}

func TestClientSetUnset(t *testing.T) {
	var got []seen
	c := server(t, 204, "", &got)
	if err := c.Set(context.Background(), "web", "db-password", "s3cret"); err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	if got[0].method != "PUT" || got[0].path != "/v1/apps/web/secrets/db-password" || json.Unmarshal([]byte(got[0].body), &body) != nil || body["value"] != "s3cret" {
		t.Fatalf("set request %+v", got[0])
	}
	if err := c.Unset(context.Background(), "web", "db-password"); err != nil {
		t.Fatal(err)
	}
	if got[1].method != "DELETE" || got[1].path != "/v1/apps/web/secrets/db-password" {
		t.Fatalf("unset request %+v", got[1])
	}
}

func TestClientErrors(t *testing.T) {
	cases := []struct {
		status int
		check  func(error) bool
	}{
		{401, func(err error) bool { return errors.Is(err, auth.ErrSignedOut) }},
		{403, func(err error) bool {
			return strings.Contains(err.Error(), "refused: caller is not in the developers group")
		}},
		{404, func(err error) bool { return errors.Is(err, ErrNotFound) }},
		{502, func(err error) bool {
			return strings.Contains(err.Error(), "shipelle server: caller is not in the developers group")
		}},
	}
	for _, tc := range cases {
		var got []seen
		c := server(t, tc.status, `{"error":"caller is not in the developers group"}`, &got)
		err := c.Unset(context.Background(), "web", "x")
		if err == nil || !tc.check(err) {
			t.Errorf("%d: %v", tc.status, err)
		}
		if err := c.Set(context.Background(), "web", "x", "never-in-error"); err == nil || strings.Contains(err.Error(), "never-in-error") {
			t.Errorf("%d set: %v", tc.status, err)
		}
	}
}

func TestClientRefusesBadNames(t *testing.T) {
	var got []seen
	c := server(t, 204, "", &got)
	ctx := context.Background()
	if _, err := c.List(ctx, "Web"); err == nil {
		t.Error("bad app listed")
	}
	if err := c.Set(ctx, "web", "DB_PASSWORD", "v"); err == nil {
		t.Error("bad secret set")
	}
	if err := c.Unset(ctx, "a--b", "x"); err == nil {
		t.Error("bad app unset")
	}
	if len(got) != 0 {
		t.Fatalf("requests made: %+v", got)
	}
}

func TestClientGet(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"app":"web","name":"db-password","value":"s3cret"}`, &got)
	v, err := c.Get(context.Background(), "web", "db-password")
	if err != nil || v != "s3cret" || got[0].method != "GET" || got[0].path != "/v1/apps/web/secrets/db-password" {
		t.Fatalf("get: %q %v %+v", v, err, got)
	}
	missing := server(t, 404, `{"error":"no secret"}`, &got)
	if _, err := missing.Get(context.Background(), "web", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.Get(context.Background(), "web", "BAD"); err == nil {
		t.Fatal("bad name read")
	}
}

func TestClientOperate(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"app":"web","state":"accepted"}`, &got)
	ctx := context.Background()
	if res, err := c.Scale(ctx, "web", 0, 2); err != nil || res["state"] != "accepted" || got[0].path != "/v1/apps/web/scale" || got[0].body != `{"max":2,"min":0}` {
		t.Fatalf("scale: %v %v %+v", res, err, got)
	}
	for _, a := range []string{"restart", "stop", "start"} {
		if _, err := c.Action(ctx, "web", a); err != nil || got[len(got)-1].path != "/v1/apps/web/"+a || got[len(got)-1].method != "POST" {
			t.Fatalf("%s: %v %+v", a, err, got[len(got)-1])
		}
	}
	if _, err := c.Action(ctx, "web", "delete"); err == nil {
		t.Fatal("unknown action accepted")
	}
	if _, err := c.Destroy(ctx, "web", "web"); err != nil || got[len(got)-1].method != "DELETE" || got[len(got)-1].path != "/v1/apps/web" {
		t.Fatalf("destroy: %v %+v", err, got[len(got)-1])
	}
	missing := server(t, 404, `{"error":"app web not found in env dev"}`, &got)
	if _, err := missing.Action(ctx, "web", "restart"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	if _, err := c.Scale(ctx, "Bad", 0, 1); err == nil {
		t.Fatal("bad app")
	}
}

func TestClientExecRefused(t *testing.T) {
	for status, want := range map[int]string{
		403: "shipelle server refused: caller is not in the developers group",
		409: "shipelle server: caller is not in the developers group",
		401: "shipelle login",
	} {
		var got []seen
		c := server(t, status, `{"error":"caller is not in the developers group"}`, &got)
		_, err := c.Exec(context.Background(), "web", ExecOptions{Replica: "web--r1-a", Shell: "/bin/bash"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: %v, want %q", status, err, want)
		}
		if len(got) != 1 || got[0].path != "/v1/apps/web/exec" || got[0].auth != "Bearer tok" {
			t.Errorf("%d: request %+v", status, got)
		}
	}
	var got []seen
	c := server(t, 404, `{"error":"app nope not found"}`, &got)
	if _, err := c.Exec(context.Background(), "web", ExecOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	if _, err := c.Exec(context.Background(), "Bad_App", ExecOptions{}); err == nil {
		t.Fatal("an invalid app name reached the server")
	}
}

func TestClientRelease(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"app":"shipelle","tag":"v0.1.40","from":"reg/shipelle:v0.1.37","to":"reg/shipelle:v0.1.40","state":"accepted"}`, &got)
	res, err := c.Release(context.Background(), "v0.1.40")
	if err != nil || res["to"] != "reg/shipelle:v0.1.40" || res["app"] != "shipelle" {
		t.Fatalf("release: %v %v", res, err)
	}
	var body map[string]string
	if got[0].method != "POST" || got[0].path != "/v1/release" || got[0].auth != "Bearer tok" || json.Unmarshal([]byte(got[0].body), &body) != nil || body["tag"] != "v0.1.40" {
		t.Fatalf("release request %+v", got[0])
	}
	for _, status := range []int{403, 409} {
		var seenErr []seen
		bad := server(t, status, `{"error":"refused for a reason"}`, &seenErr)
		if _, err := bad.Release(context.Background(), "v0.1.40"); err == nil || !strings.Contains(err.Error(), "refused for a reason") {
			t.Errorf("%d: %v", status, err)
		}
	}
}

func TestClientHealth(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"status":"ok","env":"dev","version":"v0.1.40"}`, &got)
	h, err := c.Health(context.Background())
	if err != nil || h.Status != "ok" || h.Env != "dev" || h.Version != "v0.1.40" {
		t.Fatalf("health: %+v %v", h, err)
	}
	if got[0].method != "GET" || got[0].path != "/healthz" {
		t.Fatalf("health request %+v", got[0])
	}
	var seenErr []seen
	if _, err := server(t, 503, `{"error":"down"}`, &seenErr).Health(context.Background()); err == nil {
		t.Fatal("a 503 health answered no error")
	}
}
