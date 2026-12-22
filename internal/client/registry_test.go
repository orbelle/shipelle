package client

import (
	"context"
	"strings"
	"testing"
)

func TestClientRegistryToken(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","registry":"exampleregistry.azurecr.io","username":"shipellepush-1-a","password":"pw","expires":"2026-11-30T07:00:00Z","repositories":"apps/*"}`, &got)
	tok, err := c.RegistryToken(context.Background())
	if err != nil || tok.Password != "pw" || tok.Registry != "exampleregistry.azurecr.io" || got[0].method != "POST" || got[0].path != "/v1/registry/token" {
		t.Fatalf("token: %+v %v %+v", tok, err, got)
	}
	empty := server(t, 200, `{"registry":"r"}`, &got)
	if _, err := empty.RegistryToken(context.Background()); err == nil {
		t.Fatal("a token with no password accepted")
	}
	refused := server(t, 409, `{"error":"env dev has no dev registry"}`, &got)
	if _, err := refused.RegistryToken(context.Background()); err == nil || !strings.Contains(err.Error(), "no dev registry") {
		t.Fatalf("409: %v", err)
	}
}

func TestClientCreateAppAndDeployFrom(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","app":"hello","repository":"exampleregistry.azurecr.io/apps/hello","deployed":false}`, &got)
	res, err := c.CreateApp(context.Background(), "hello")
	if err != nil || res.Repository != "exampleregistry.azurecr.io/apps/hello" || got[0].path != "/v1/apps/hello/create" {
		t.Fatalf("create: %+v %v", res, err)
	}
	if _, err := c.CreateApp(context.Background(), "Bad"); err == nil {
		t.Fatal("bad app sent")
	}
	d := server(t, 200, `{"app":"hello","image":"x","revision":"hello--d1"}`, &got)
	if _, err := d.DeployFrom(context.Background(), "hello", "cfg", "v1", "shipelle"); err != nil || !strings.Contains(got[len(got)-1].body, `"source":"shipelle"`) {
		t.Fatalf("deploy from dev: %v %+v", err, got[len(got)-1])
	}
	if _, err := d.Deploy(context.Background(), "hello", "cfg", "v1"); err != nil || strings.Contains(got[len(got)-1].body, "source") {
		t.Fatalf("deploy: %v %+v", err, got[len(got)-1])
	}
}
