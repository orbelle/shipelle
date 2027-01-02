package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStorageCreate(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","bucket":"web","app":"web","account":"devstorage","created":true,"vars":["BUCKET_NAME","AZURE_STORAGE_ACCOUNT","AZURE_STORAGE_BLOB_ENDPOINT","AZURE_STORAGE_SAS_TOKEN"],"revision":"web--s1"}`
	code, out, errOut := runRead(f.deps(), "storage", "create", "-a", "web")
	if code != 0 || !strings.Contains(out, "created bucket web for app web in env dev (storage account devstorage)") || !strings.Contains(out, "set BUCKET_NAME, AZURE_STORAGE_ACCOUNT, AZURE_STORAGE_BLOB_ENDPOINT, AZURE_STORAGE_SAS_TOKEN as secrets of web; new revision web--s1") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "POST /v1/storage/web" || f.bodies[0]["app"] != "web" {
		t.Fatalf("call %v %v", f.calls, f.bodies)
	}
	f.answer = `{"bucket":"uploads","app":"web","created":false,"vars":["BUCKET_NAME"],"revision":"web--s2"}`
	if code, out, _ := runRead(f.deps(), "storage", "create", "uploads", "--app", "web"); code != 0 || !strings.Contains(out, "renewed the access to bucket uploads") || f.calls[1] != "POST /v1/storage/uploads" {
		t.Fatalf("again: %d %q %v", code, out, f.calls)
	}
	code, out, _ = runRead(f.deps(), "storage", "create", "-a", "web", "--json")
	var res map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res["revision"] != "web--s2" {
		t.Fatalf("json: %d %q", code, out)
	}
	f.status, f.answer = 409, `{"error":"bucket taken belongs to app api"}`
	if code, _, errOut := runRead(f.deps(), "storage", "create", "taken", "-a", "web"); code != 1 || !strings.Contains(errOut, "belongs to app api") {
		t.Fatalf("refused: %d %q", code, errOut)
	}
	f.status, f.answer = 404, "404 page not found"
	if code, _, errOut := runRead(f.deps(), "storage", "create", "-a", "web"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Fatalf("older server: %d %q", code, errOut)
	}
}

func TestStorageUsage(t *testing.T) {
	f := newFakeDBServer(t)
	for _, args := range [][]string{{"storage"}, {"storage", "rotate"}, {"storage", "create"}, {"storage", "create", "web"}, {"storage", "create", "a", "b", "-a", "web"}, {"storage", "create", "-a", "Web"}, {"storage", "create", "Bad_Name", "-a", "web"}, {"storage", "list", "extra"}, {"storage", "destroy"}, {"storage", "destroy", "Bad_Name", "--confirm", "Bad_Name"}} {
		if code, _, errOut := runRead(f.deps(), args...); code != 2 || !strings.Contains(errOut, "shipelle") {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("requests made: %v", f.calls)
	}
}

func TestStorageList(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","account":"devstorage","buckets":[{"name":"web","app":"web","created":"2026-12-07T10:00:00Z","createdBy":"dev@example.com","keysValidUntil":["2027-12-07T10:00:00Z"],"renewal":"the app is stopped"}]}`
	code, out, errOut := runRead(f.deps(), "storage", "list")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 2 || strings.Join(strings.Fields(lines[0]), " ") != "BUCKET APP CREATED CREATED BY KEY VALID UNTIL RENEWAL" || strings.Join(strings.Fields(lines[1]), " ") != "web web 2026-12-07T10:00:00Z dev@example.com 2027-12-07T10:00:00Z the app is stopped" {
		t.Fatalf("list: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "GET /v1/storage" {
		t.Fatalf("call %v", f.calls)
	}
	f.answer = `{"buckets":[]}`
	if code, out, _ := runRead(f.deps(), "storage", "list"); code != 0 || out != "no buckets in env dev\n" {
		t.Fatalf("empty: %d %q", code, out)
	}
	if code, out, _ := runRead(f.deps(), "storage", "list", "--json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty json: %d %q", code, out)
	}
}

func TestStorageDestroy(t *testing.T) {
	f := newFakeDBServer(t)
	if code, _, errOut := runRead(f.deps(), "storage", "destroy", "web"); code != 2 || !strings.Contains(errOut, "shipelle storage destroy web --confirm web") {
		t.Fatalf("no confirm: %d %q", code, errOut)
	}
	if code, _, errOut := runRead(f.deps(), "storage", "destroy", "web", "--confirm", "api"); code != 2 || !strings.Contains(errOut, "nothing destroyed") {
		t.Fatalf("wrong confirm: %d %q", code, errOut)
	}
	if len(f.calls) != 0 {
		t.Fatalf("requests made: %v", f.calls)
	}
	f.answer = `{"bucket":"web","app":"web","state":"destroyed","secretsRemoved":["BUCKET_NAME","AZURE_STORAGE_ACCOUNT","AZURE_STORAGE_BLOB_ENDPOINT","AZURE_STORAGE_SAS_TOKEN"],"revision":"web--s3"}`
	code, out, errOut := runRead(f.deps(), "storage", "destroy", "web", "--confirm", "web")
	if code != 0 || !strings.Contains(out, "destroyed bucket web in env dev; its access key is revoked") || !strings.Contains(out, "removed BUCKET_NAME, AZURE_STORAGE_ACCOUNT, AZURE_STORAGE_BLOB_ENDPOINT, AZURE_STORAGE_SAS_TOKEN from app web; new revision web--s3") {
		t.Fatalf("destroy: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "DELETE /v1/storage/web" {
		t.Fatalf("call %v", f.calls)
	}
	d := f.deps()
	d.stdin = strings.NewReader("web\n")
	d.stdinTerminal = func() bool { return true }
	if code, _, errOut := runRead(d, "storage", "destroy", "web"); code != 0 || !strings.Contains(errOut, "Type the bucket's name to confirm") {
		t.Fatalf("prompt: %d %q", code, errOut)
	}
}
