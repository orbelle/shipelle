package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeBlobs struct {
	mu    sync.Mutex
	blobs map[string]string
	token string
}

func newFakeBlobs(t *testing.T, token string) (*fakeBlobs, *httptest.Server) {
	f := &fakeBlobs{blobs: map[string]string{}, token: token}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.RawQuery != f.token {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet:
			v, ok := f.blobs[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, v)
		case http.MethodPut:
			if r.Header.Get("x-ms-blob-type") != "BlockBlob" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			b, _ := io.ReadAll(r.Body)
			f.blobs[r.URL.Path] = string(b)
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func testBucket(srv *httptest.Server, token string) (bucket, bool) {
	env := map[string]string{"AZURE_STORAGE_BLOB_ENDPOINT": srv.URL, "BUCKET_NAME": "storage-demo", "AZURE_STORAGE_SAS_TOKEN": token}
	return bucketFrom(func(k string) string { return env[k] }, srv.Client())
}

func TestBootReadsBackWhatEarlierBootsWrote(t *testing.T) {
	token := "sv=2021-12-02&si=shipelle-x&sr=c&spr=https&sig=abc"
	f, srv := newFakeBlobs(t, token)
	b, ok := testBucket(srv, "?"+token)
	if !ok {
		t.Fatal("not attached")
	}
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	msg, err := boot(ctx, b, "storage-demo--r1 replica-a", at)
	if err != nil || msg != "storage: boot 1" {
		t.Fatalf("first: %q %v", msg, err)
	}
	msg, err = boot(ctx, b, "storage-demo--r2 replica-b", at.Add(time.Minute))
	if err != nil || msg != "storage: boot 2; earlier: storage-demo--r1 replica-a 2026-12-07T10:00:00Z" {
		t.Fatalf("second: %q %v", msg, err)
	}
	msg, err = boot(ctx, b, "storage-demo--r2 replica-c", at.Add(2*time.Minute))
	if err != nil || !strings.HasPrefix(msg, "storage: boot 3; earlier: storage-demo--r1 replica-a") || !strings.Contains(msg, "| storage-demo--r2 replica-b") {
		t.Fatalf("third: %q %v", msg, err)
	}
	if got := f.blobs["/storage-demo/boots"]; strings.Count(got, "\n") != 3 {
		t.Fatalf("blob: %q", got)
	}
	rec := httptest.NewRecorder()
	handler(b, true).ServeHTTP(rec, httptest.NewRequest("GET", "/boots", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "replica-c") {
		t.Fatalf("/boots: %d %q", rec.Code, rec.Body.String())
	}
}

func TestBootRefusedKey(t *testing.T) {
	_, srv := newFakeBlobs(t, "sig=right")
	b, _ := testBucket(srv, "sig=wrong")
	if _, err := boot(context.Background(), b, "r1 a", time.Now()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a wrong key: %v", err)
	}
}

func TestNotAttached(t *testing.T) {
	if _, ok := bucketFrom(func(string) string { return "" }, http.DefaultClient); ok {
		t.Fatal("attached with no variables")
	}
	rec := httptest.NewRecorder()
	handler(bucket{}, false).ServeHTTP(rec, httptest.NewRequest("GET", "/boots", nil))
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "shipelle storage create") {
		t.Fatalf("/boots: %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	handler(bucket{}, false).ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 {
		t.Fatalf("/healthz: %d", rec.Code)
	}
}

func TestWhoami(t *testing.T) {
	env := map[string]string{"CONTAINER_APP_REVISION": "storage-demo--r1", "CONTAINER_APP_REPLICA_NAME": "storage-demo--r1-abc"}
	if got := whoami(func(k string) string { return env[k] }); got != "storage-demo--r1 storage-demo--r1-abc" {
		t.Fatalf("whoami: %q", got)
	}
}
