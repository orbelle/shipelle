package client

import (
	"context"
	"strings"
	"testing"
)

func TestClientSecrets(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","app":"web","names":["database-url"],"secrets":[{"name":"database-url","env":"DATABASE_URL","digest":"abc123def456"}]}`, &got)
	s, err := c.Secrets(context.Background(), "web")
	if err != nil || len(s) != 1 || s[0].Env != "DATABASE_URL" || s[0].Digest != "abc123def456" || got[0].method != "GET" || got[0].path != "/v1/apps/web/secrets" {
		t.Fatalf("secrets: %+v %v %+v", s, err, got)
	}
	old := server(t, 200, `{"env":"dev","app":"web","names":["a"]}`, &got)
	if s, err := old.Secrets(context.Background(), "web"); err != nil || len(s) != 1 || s[0].Name != "a" || s[0].Digest != "" {
		t.Fatalf("old server: %+v %v", s, err)
	}
	if _, err := c.Secrets(context.Background(), "Web"); err == nil {
		t.Fatal("bad app accepted")
	}
}

func TestClientDeploySecrets(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","app":"web","names":["database-url"],"vars":["DATABASE_URL"],"revision":"web--d1","state":"accepted"}`, &got)
	res, err := c.DeploySecrets(context.Background(), "web")
	if err != nil || res.Revision != "web--d1" || strings.Join(res.Vars, ",") != "DATABASE_URL" || got[0].method != "POST" || got[0].path != "/v1/apps/web/secrets/deploy" {
		t.Fatalf("deploy: %+v %v %+v", res, err, got)
	}
	self := server(t, 409, `{"error":"refusing to deploy secrets into shipelle"}`, &got)
	if _, err := self.DeploySecrets(context.Background(), "shipelle"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("conflict: %v", err)
	}
}

func TestClientGlobalSecrets(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","app":"global","names":["log-level"],"secrets":[{"name":"log-level","env":"LOG_LEVEL","digest":"abc","source":"global"}]}`, &got)
	s, err := c.Secrets(context.Background(), "")
	if err != nil || len(s) != 1 || s[0].Source != "global" || got[0].path != "/v1/secrets" {
		t.Fatalf("list: %+v %v %+v", s, err, got)
	}
	got = nil
	put := server(t, 204, "", &got)
	if err := put.Set(context.Background(), "", "log-level", "v"); err != nil || got[0].method != "PUT" || got[0].path != "/v1/secrets/log-level" {
		t.Fatalf("set: %v %+v", err, got)
	}
	got = nil
	if err := put.Unset(context.Background(), "", "log-level"); err != nil || got[0].method != "DELETE" || got[0].path != "/v1/secrets/log-level" {
		t.Fatalf("unset: %v %+v", err, got)
	}
	got = nil
	roll := server(t, 200, `{"env":"dev","failed":0,"apps":[{"app":"web","revision":"web--d1"}]}`, &got)
	res, err := roll.DeployGlobalSecrets(context.Background())
	if err != nil || len(res.Apps) != 1 || res.Apps[0].Revision != "web--d1" || got[0].method != "POST" || got[0].path != "/v1/secrets/deploy" {
		t.Fatalf("deploy: %+v %v %+v", res, err, got)
	}
	if _, err := c.Secrets(context.Background(), "global"); err == nil {
		t.Fatal("app global accepted")
	}
}
