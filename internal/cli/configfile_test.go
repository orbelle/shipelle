package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const webToml = `version = 1
name = "web"
image = "web"
port = 8080
health = "/healthz"
secrets = ["existing"]
`

const workerToml = `version = 1
name = "worker"
image = "worker"
port = 9090
health = "/healthz"
`

func severalAppRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "deploy", "web.toml"), webToml)
	writeFile(t, filepath.Join(dir, "deploy", "worker.toml"), workerToml)
	return dir
}

func inDir(t *testing.T, dir string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
}

func TestDirAndConfigRefused(t *testing.T) {
	dir := severalAppRepo(t)
	cfg := filepath.Join(dir, "deploy", "web.toml")
	f := newFakeServer(t)
	for _, args := range [][]string{
		{"config", "--dir", dir, "--config", cfg},
		{"init", "--dir", dir, "--config", cfg},
		{"deploy", "--dir", dir, "--config", cfg, "--tag", "v1"},
	} {
		code, _, errOut := runShipelle(args...)
		if code != 2 || !strings.Contains(errOut, "give --dir or --config, not both") {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	n := len(f.requests)
	if code, _, errOut := runSecrets(f.deps(""), "sync", "--dir", dir, "--config", cfg); code != 2 || !strings.Contains(errOut, "give --dir or --config, not both") || len(f.requests) != n {
		t.Errorf("secrets sync both: %d %q", code, errOut)
	}
	if b, _ := os.ReadFile(cfg); string(b) != webToml {
		t.Fatal("a refused init changed the file")
	}
}

func TestSkillAndHelpDocumentConfig(t *testing.T) {
	code, help, _ := runShipelle("help", "deploy")
	if code != 0 {
		t.Fatalf("shipelle help deploy: %d", code)
	}
	skill := skillText()
	for _, want := range []string{"shipelle deploy --config deploy/web.toml", "Several apps in one repo, as fly deploy --config"} {
		if !strings.Contains(help, want) {
			t.Errorf("shipelle help deploy lacks %q", want)
		}
		if !strings.Contains(skill, want) {
			t.Errorf("shipelle --skill lacks %q", want)
		}
	}
	if !strings.Contains(topicText("deploy"), "--config <file>") {
		t.Error("shipelle help deploy does not document --config")
	}
}
