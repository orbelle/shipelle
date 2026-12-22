package client

import (
	"context"
	"testing"
)

func TestCheckLogin(t *testing.T) {
	var got []string
	c := readServer(t, map[string]string{
		"/v1/checks/login": `{"ok":true,"email":"shipelle-check@example.com","user_id":"user_01CHECK","me":{"name":"shipelle-check@example.com","developer":true}}`,
	}, &got)
	res, err := c.CheckLogin(context.Background())
	if err != nil || res["ok"] != true || res["email"] != "shipelle-check@example.com" {
		t.Fatalf("%v %v", res, err)
	}
	if len(got) != 1 || got[0] != "POST /v1/checks/login Bearer tok" {
		t.Fatalf("requests %v", got)
	}
}
