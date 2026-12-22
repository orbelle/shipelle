package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const syncAppToml = `version = 1
name = "web"
image = "web"
port = 8080
health = "/healthz"
secrets = ["existing"]

[env.dev]
secrets = ["existing"]
`

func appRepo(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deploy", "app.toml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSecretsSyncReadsAppToml(t *testing.T) {
	f := newFakeServer(t)
	f.secrets["web--other"] = "x"
	dir := appRepo(t, syncAppToml)
	code, out, errOut := runSecrets(f.deps(""), "sync", "--dir", dir)
	if code != 0 || !strings.Contains(out, "synced existing -> /mnt/secrets/existing") || !strings.Contains(out, "new revision") {
		t.Fatalf("sync: %d %q %q", code, out, errOut)
	}
	if f.requests[len(f.requests)-1] != "POST /v1/apps/web/secrets/sync" || f.bodies[len(f.bodies)-1] != "existing" {
		t.Fatalf("request: %v %v", f.requests, f.bodies)
	}
	if strings.Contains(out+errOut, "old-value") {
		t.Fatal("value printed")
	}
	code, out, _ = runSecrets(f.deps(""), "sync", "web", "--dir", dir, "--json")
	var v struct {
		App         string   `json:"app"`
		Names       []string `json:"names"`
		Mount       string   `json:"mount"`
		NewRevision bool     `json:"newRevision"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.App != "web" || v.Mount != "/mnt/secrets" || !v.NewRevision || strings.Join(v.Names, ",") != "existing" {
		t.Fatalf("json: %d %q", code, out)
	}
}

func TestSecretsSyncRefuses(t *testing.T) {
	f := newFakeServer(t)
	dir := appRepo(t, syncAppToml)
	if code, _, errOut := runSecrets(f.deps(""), "sync", "--dir", t.TempDir()); code != 1 || !strings.Contains(errOut, "shipelle init") {
		t.Fatalf("no app.toml: %d %q", code, errOut)
	}
	if code, _, errOut := runSecrets(f.deps(""), "sync", "orders", "--dir", dir); code != 2 || !strings.Contains(errOut, "names app web, not orders") {
		t.Fatalf("mismatch: %d %q", code, errOut)
	}
	n := len(f.requests)
	if code, _, _ := runSecrets(f.deps(""), "sync", "a", "b", "--dir", dir); code != 2 || len(f.requests) != n {
		t.Fatalf("two apps: %d", code)
	}
	delete(f.secrets, "web--existing")
	code, out, errOut := runSecrets(f.deps(""), "sync", "--dir", dir, "--json")
	var m struct {
		Missing []string `json:"missing"`
	}
	if code != 1 || json.Unmarshal([]byte(out), &m) != nil || strings.Join(m.Missing, ",") != "existing" || !strings.Contains(errOut, "shipelle secrets set web") {
		t.Fatalf("missing: %d %q %q", code, out, errOut)
	}
	delete(f.apps, "web")
	f.secrets["web--existing"] = "v"
	if code, _, errOut := runSecrets(f.deps(""), "sync", "--dir", dir); code != 1 || !strings.Contains(errOut, "not deployed") {
		t.Fatalf("not deployed: %d %q", code, errOut)
	}
	f.status = 403
	if code, _, errOut := runSecrets(f.deps(""), "sync", "--dir", dir); code != 1 || !strings.Contains(errOut, "refused") {
		t.Fatalf("refused: %d %q", code, errOut)
	}
}

func TestSecretsSyncReadsConfigFile(t *testing.T) {
	f := newFakeServer(t)
	dir := severalAppRepo(t)
	code, out, errOut := runSecrets(f.deps(""), "sync", "web", "--config", filepath.Join(dir, "deploy", "web.toml"))
	if code != 0 || !strings.Contains(out, "synced existing -> /mnt/secrets/existing") {
		t.Fatalf("sync --config: %d %q %q", code, out, errOut)
	}
	if f.requests[len(f.requests)-1] != "POST /v1/apps/web/secrets/sync" {
		t.Fatalf("request: %v", f.requests)
	}
	if code, _, errOut := runSecrets(f.deps(""), "sync", "web", "--config", filepath.Join(dir, "deploy", "worker.toml")); code != 2 || !strings.Contains(errOut, "worker.toml names app worker, not web") {
		t.Fatalf("sync --config mismatch: %d %q", code, errOut)
	}
}
