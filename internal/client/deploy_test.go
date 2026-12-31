package client

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestClientDeploy(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","app":"hello","image":"reg/shipelle-hello:v1","revision":"hello--d1","previous":"hello--d0","created":false,"secrets":["greeting"],"state":"accepted"}`, &got)
	res, err := c.Deploy(context.Background(), "hello", "version = 1\n", "v1")
	if err != nil || res.Revision != "hello--d1" || res.Previous != "hello--d0" || res.Image != "reg/shipelle-hello:v1" || res.Created || strings.Join(res.Secrets, ",") != "greeting" {
		t.Fatalf("deploy: %+v %v", res, err)
	}
	if got[0].method != "POST" || got[0].path != "/v1/apps/hello/deploy" || got[0].body != `{"config":"version = 1\n","tag":"v1"}` {
		t.Fatalf("request %+v", got[0])
	}
	missing := server(t, 409, `{"error":"app hello declares secrets that are not set","missing":["greeting"]}`, &got)
	_, err = missing.Deploy(context.Background(), "hello", "x", "v1")
	var me *MissingSecretsError
	if !errors.As(err, &me) || strings.Join(me.Missing, ",") != "greeting" {
		t.Fatalf("missing: %v", err)
	}
	self := server(t, 409, `{"error":"refusing to deploy shipelle: it is the shipelle server itself"}`, &got)
	if _, err := self.Deploy(context.Background(), "shipelle", "x", "v1"); err == nil || !strings.Contains(err.Error(), "shipelle server itself") {
		t.Fatalf("conflict: %v", err)
	}
	gone := server(t, 404, `{}`, &got)
	if _, err := gone.Deploy(context.Background(), "hello", "x", "v1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	garbled := server(t, 200, `not json`, &got)
	if _, err := garbled.Deploy(context.Background(), "hello", "x", "v1"); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("unreadable: %v", err)
	}
	n := len(got)
	if _, err := c.Deploy(context.Background(), "Bad", "x", "v1"); err == nil || len(got) != n {
		t.Fatal("bad name sent")
	}
}

func TestClientRollback(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"app":"hello","failed":"hello--d1","serving":"hello--d0","activated":false,"deactivated":true}`, &got)
	res, err := c.Rollback(context.Background(), "hello", "hello--d1")
	if err != nil || res.Serving != "hello--d0" || !res.Deactivated || res.Activated || res.Failed != "hello--d1" {
		t.Fatalf("rollback: %+v %v", res, err)
	}
	if got[0].method != "POST" || got[0].path != "/v1/apps/hello/rollback" || got[0].body != `{"failed":"hello--d1"}` {
		t.Fatalf("request %+v", got[0])
	}
	if _, err := server(t, 409, `{"error":"cpu 4 is above the limit","code":"over_limit"}`, &got).Rollback(context.Background(), "hello", "hello--d1"); err == nil || errors.Is(err, ErrNothingHealthy) || !strings.Contains(err.Error(), "cpu 4 is above the limit") {
		t.Fatalf("a refusal by a limit: %v", err)
	}
	if _, err := server(t, 409, `{"error":"nothing healthy"}`, &got).Rollback(context.Background(), "hello", "hello--d1"); !errors.Is(err, ErrNothingHealthy) {
		t.Fatalf("409: %v", err)
	}
	if _, err := server(t, 404, `{}`, &got).Rollback(context.Background(), "hello", "hello--d1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	if _, err := server(t, 200, `{}`, &got).Rollback(context.Background(), "hello", "hello--d1"); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("no serving: %v", err)
	}
	n := len(got)
	if _, err := c.Rollback(context.Background(), "Bad", "x"); err == nil || len(got) != n {
		t.Fatal("bad name sent")
	}
}
