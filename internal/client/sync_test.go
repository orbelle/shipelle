package client

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestClientSync(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","app":"web","names":["a"],"mount":"/mnt/secrets","newRevision":true,"restarted":[],"state":"accepted"}`, &got)
	res, err := c.Sync(context.Background(), "web", []string{"a"})
	if err != nil || res.Mount != "/mnt/secrets" || !res.NewRevision || strings.Join(res.Names, ",") != "a" {
		t.Fatalf("sync: %+v %v", res, err)
	}
	if got[0].method != "POST" || got[0].path != "/v1/apps/web/secrets/sync" || got[0].body != `{"names":["a"]}` {
		t.Fatalf("request %+v", got[0])
	}
	if _, err := c.Sync(context.Background(), "web", nil); err != nil || got[1].body != `{"names":[]}` {
		t.Fatalf("no names: %v %+v", err, got[1])
	}
	missing := server(t, 409, `{"error":"app web declares secrets that are not set","missing":["b"]}`, &got)
	_, err = missing.Sync(context.Background(), "web", []string{"b"})
	var me *MissingSecretsError
	if !errors.As(err, &me) || strings.Join(me.Missing, ",") != "b" {
		t.Fatalf("missing: %v", err)
	}
	self := server(t, 409, `{"error":"refusing to sync secrets into shipelle"}`, &got)
	if _, err := self.Sync(context.Background(), "shipelle", nil); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("conflict: %v", err)
	}
	n := len(got)
	if _, err := c.Sync(context.Background(), "web", []string{"Bad"}); err == nil || len(got) != n {
		t.Fatal("bad name sent")
	}
}
