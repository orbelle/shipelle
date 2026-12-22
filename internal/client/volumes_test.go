package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/orbelle/shipelle/internal/auth"
)

func TestVolumeCalls(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+string(b))
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/web/volumes":
			_, _ = w.Write([]byte(`{"volumes":[{"name":"data","sizeGB":1,"share":"web-data","registered":true,"mountedAt":"/data"}]}`))
		case "POST /v1/apps/web/volumes":
			_, _ = w.Write([]byte(`{"volume":"data","sizeGB":2}`))
		case "DELETE /v1/apps/web/volumes/data":
			_, _ = w.Write([]byte(`{"destroyed":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := Client{URL: srv.URL, Tokens: auth.Static("t"), HTTP: srv.Client()}
	ctx := context.Background()
	vols, err := c.Volumes(ctx, "web")
	if err != nil || len(vols) != 1 || vols[0] != (Volume{Name: "data", SizeGB: 1, Share: "web-data", Registered: true, MountedAt: "/data"}) {
		t.Fatalf("list: %+v %v", vols, err)
	}
	if res, err := c.CreateVolume(ctx, "web", "data", 2); err != nil || res["volume"] != "data" {
		t.Fatalf("create: %v %v", res, err)
	}
	if res, err := c.DestroyVolume(ctx, "web", "data", "data"); err != nil || res["destroyed"] != true {
		t.Fatalf("destroy: %v %v", res, err)
	}
	want := []string{"GET /v1/apps/web/volumes ", `POST /v1/apps/web/volumes {"name":"data","sizeGB":2}`, `DELETE /v1/apps/web/volumes/data {"confirm":"data"}`}
	if len(seen) != 3 || seen[0] != want[0] || seen[1] != want[1] || seen[2] != want[2] {
		t.Fatalf("calls: %q", seen)
	}
	if _, err := c.Volumes(ctx, "Bad"); err == nil {
		t.Fatal("a bad app name was sent")
	}
	if _, err := c.DestroyVolume(ctx, "web", "logs", "logs"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}
