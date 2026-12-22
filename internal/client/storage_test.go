package client

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestClientStorage(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"env":"dev","account":"devstorage","buckets":[{"name":"web","app":"web","createdBy":"dev@example.com"}]}`, &got)
	list, err := c.Storage(context.Background())
	if err != nil || list.Account != "devstorage" || len(list.Buckets) != 1 || list.Buckets[0].App != "web" || list.Buckets[0].CreatedBy != "dev@example.com" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if got[0].method != "GET" || got[0].path != "/v1/storage" {
		t.Fatalf("list request %+v", got[0])
	}
	empty := server(t, 200, `{"buckets":null}`, &got)
	if list, err := empty.Storage(context.Background()); err != nil || list.Buckets == nil {
		t.Fatalf("empty: %+v %v", list, err)
	}
}

func TestClientCreateDestroyStorage(t *testing.T) {
	var got []seen
	c := server(t, 200, `{"bucket":"files","app":"web","vars":["BUCKET_NAME"],"revision":"web--x"}`, &got)
	res, err := c.CreateStorage(context.Background(), "files", "web")
	if err != nil || res["revision"] != "web--x" {
		t.Fatalf("create: %v %v", res, err)
	}
	if got[0].method != "POST" || got[0].path != "/v1/storage/files" || got[0].body != `{"app":"web"}` {
		t.Fatalf("create request %+v", got[0])
	}
	if _, err := c.DestroyStorage(context.Background(), "files"); err != nil {
		t.Fatal(err)
	}
	if got[1].method != "DELETE" || got[1].path != "/v1/storage/files" || got[1].body != "" {
		t.Fatalf("destroy request %+v", got[1])
	}
	if _, err := c.CreateStorage(context.Background(), "Bad_Name", "web"); err == nil || len(got) != 2 {
		t.Fatalf("bad bucket name sent: %v", err)
	}
}

func TestClientStorageErrors(t *testing.T) {
	var got []seen
	old := server(t, 404, "404 page not found", &got)
	if _, err := old.CreateStorage(context.Background(), "web", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("older server: %v", err)
	}
	missing := server(t, 404, `{"error":"app ghost not found in env dev"}`, &got)
	if _, err := missing.CreateStorage(context.Background(), "ghost", "ghost"); err == nil || !strings.Contains(err.Error(), "app ghost not found") {
		t.Fatalf("missing app: %v", err)
	}
	refused := server(t, 409, `{"error":"bucket taken belongs to app api"}`, &got)
	if _, err := refused.DestroyStorage(context.Background(), "taken"); err == nil || !strings.Contains(err.Error(), "belongs to app api") {
		t.Fatalf("conflict: %v", err)
	}
}
