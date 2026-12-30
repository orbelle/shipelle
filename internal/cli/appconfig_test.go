package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/appconfig"
)

func runShipelle(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(deps{}, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

const goodDockerfile = "FROM golang AS build\nFROM gcr.io/distroless/static:nonroot\nEXPOSE 8080\n"

func TestSchemaCommand(t *testing.T) {
	code, out, _ := runShipelle("schema")
	if code != 0 || out != string(appconfig.Schema) {
		t.Fatalf("shipelle schema: code %d", code)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("shipelle schema is not JSON: %v", err)
	}
}

func TestInitWritesValidStarter(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "orders-api")
	writeFile(t, filepath.Join(dir, "Dockerfile"), goodDockerfile)
	code, out, errOut := runShipelle("init", "--dir", dir)
	if code != 0 {
		t.Fatalf("shipelle init: code %d, %s", code, errOut)
	}
	if !strings.Contains(out, "Dockerfile: ok") {
		t.Fatalf("shipelle init output %q", out)
	}
	code, out, errOut = runShipelle("config", "--dir", dir, "--env", "dev", "--json")
	if code != 0 {
		t.Fatalf("shipelle config on the starter: code %d, %s", code, errOut)
	}
	var v struct {
		Env    string `json:"env"`
		Name   string `json:"name"`
		Port   int    `json:"port"`
		Health string `json:"health"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	if v.Env != "dev" || v.Name != "orders-api" || v.Port != 8080 || v.Health != "/healthz" {
		t.Fatalf("config %+v", v)
	}
}

func TestInitReportsDockerfileProblems(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := runShipelle("init", "--dir", dir, "--name", "web")
	if code != 1 || !strings.Contains(errOut, "no Dockerfile") {
		t.Fatalf("no Dockerfile: code %d, %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, appconfig.File)); err != nil {
		t.Fatalf("starter not written: %v", err)
	}
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "Dockerfile"), "FROM node\nEXPOSE 3000\n")
	code, _, errOut = runShipelle("init", "--dir", other, "--name", "web", "--port", "8080")
	if code != 1 || !strings.Contains(errOut, "EXPOSE 8080") || !strings.Contains(errOut, "root") {
		t.Fatalf("Dockerfile problems: code %d, %q", code, errOut)
	}
}

func TestInitRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Dockerfile"), goodDockerfile)
	writeFile(t, filepath.Join(dir, appconfig.File), "keep")
	code, _, errOut := runShipelle("init", "--dir", dir, "--name", "web")
	if code != 1 || !strings.Contains(errOut, "--force") {
		t.Fatalf("overwrite: code %d, %q", code, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, appconfig.File)); string(b) != "keep" {
		t.Fatal("existing file was overwritten")
	}
	if code, _, errOut := runShipelle("init", "--dir", dir, "--name", "web", "--force"); code != 0 {
		t.Fatalf("--force: code %d, %s", code, errOut)
	}
}

func TestInitRefusesBadName(t *testing.T) {
	code, _, errOut := runShipelle("init", "--dir", t.TempDir(), "--name", "Bad_Name")
	if code != 2 || !strings.Contains(errOut, "name") {
		t.Fatalf("bad name: code %d, %q", code, errOut)
	}
}

func TestConfigCommandRefusesNoHealth(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, appconfig.File), "version = 1\nname = \"web\"\nimage = \"web\"\nport = 8080\n")
	code, _, errOut := runShipelle("config", "--dir", dir)
	if code != 1 || !strings.Contains(errOut, "health") {
		t.Fatalf("no health: code %d, %q", code, errOut)
	}
}

func TestConfigCommandEnvOverride(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, appconfig.File), appconfig.Starter("web", 8080, "dev")+"\n[env.dev.scale]\nmin = 1\n")
	code, out, errOut := runShipelle("config", "--dir", dir, "--env", "dev")
	if code != 0 || !strings.Contains(out, "scale     1-1") || errOut != "" {
		t.Fatalf("dev override: code %d, %q %q", code, out, errOut)
	}
	code, out, errOut = runShipelle("config", "--dir", dir)
	if code != 0 || !strings.Contains(out, "scale     0-1") || !strings.Contains(errOut, "shown without the overrides of any environment (deploy/app.toml has dev;") {
		t.Fatalf("no environment: code %d, %q %q", code, out, errOut)
	}
}

func TestConfigCommandConcurrency(t *testing.T) {
	config := func(line string, args ...string) (int, string, string) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, appconfig.File), strings.Replace(appconfig.Starter("web", 8080, ""), "max = 1\n", "max = 4\n"+line, 1))
		return runShipelle(append([]string{"config", "--dir", dir}, args...)...)
	}
	if code, out, errOut := config("concurrency = 50\n"); code != 0 || !strings.Contains(out, "requests  50 at once per replica\n") {
		t.Fatalf("limit: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := config("concurrency = 50\n", "--json"); code != 0 || !strings.Contains(out, `"concurrency": 50`) {
		t.Fatalf("limit as json: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := config(""); code != 0 || strings.Contains(out, "requests") {
		t.Fatalf("no limit: %d %q %q", code, out, errOut)
	}
	for _, bad := range []string{"0", "-3"} {
		code, out, errOut := config("concurrency = " + bad + "\n")
		if code != 1 || out != "" || !strings.Contains(errOut, "/scale/concurrency") || !strings.Contains(errOut, "minimum: got "+bad+", want 1") {
			t.Fatalf("limit %s: %d %q %q", bad, code, out, errOut)
		}
	}
}

func TestConfigCommandAccess(t *testing.T) {
	for text, want := range map[string]string{
		appconfig.Starter("web", 8080, "dev"): "access    private",
		strings.Replace(appconfig.Starter("web", 8080, "dev"), "access = \"private\"", "ingress = \"external\"", 1): "access    public",
		strings.Replace(appconfig.Starter("web", 8080, "dev"), "access = \"private\"", "ingress = \"internal\"", 1): "access    internal",
		strings.Replace(appconfig.Starter("web", 8080, "dev"), "access = \"private\"\n", "", 1):                     "access    private",
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, appconfig.File), text)
		code, out, errOut := runShipelle("config", "--dir", dir)
		if code != 0 || !strings.Contains(out, want+"\n") {
			t.Fatalf("want %q: code %d, %q %q", want, code, out, errOut)
		}
	}
}

func TestConfigCommandNoFile(t *testing.T) {
	code, _, errOut := runShipelle("config", "--dir", t.TempDir())
	if code != 1 || !strings.Contains(errOut, "shipelle init") {
		t.Fatalf("no file: code %d, %q", code, errOut)
	}
}

func TestConfigReadsConfigFile(t *testing.T) {
	dir := severalAppRepo(t)
	for file, app := range map[string]string{"web.toml": "web", "worker.toml": "worker"} {
		code, out, errOut := runShipelle("config", "--config", filepath.Join(dir, "deploy", file))
		if code != 0 || !strings.Contains(out, "name      "+app+"\n") {
			t.Errorf("config --config %s: %d %q %q", file, code, out, errOut)
		}
	}
	inDir(t, dir)
	if code, out, errOut := runShipelle("config", "--config", "deploy/worker.toml", "--json"); code != 0 || !strings.Contains(out, `"name": "worker"`) {
		t.Errorf("relative --config: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := runShipelle("config", "--config", "deploy/none.toml"); code != 1 || !strings.Contains(errOut, "no deploy/none.toml: run shipelle init --config deploy/none.toml") {
		t.Errorf("missing --config file: %d %q", code, errOut)
	}
	writeFile(t, filepath.Join(dir, "deploy", "bad.toml"), "version = 1\nname = \"Bad Name\"\n")
	if code, _, errOut := runShipelle("config", "--config", "deploy/bad.toml"); code != 1 || !strings.Contains(errOut, "shipelle: deploy/bad.toml is not valid:") {
		t.Errorf("invalid --config file: %d %q", code, errOut)
	}
	if code, _, errOut := runShipelle("config"); code != 1 || !strings.Contains(errOut, "no deploy/app.toml: run shipelle init") {
		t.Errorf("--dir alone, no app.toml: %d %q", code, errOut)
	}
}

func TestInitWritesConfigFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Dockerfile"), goodDockerfile)
	inDir(t, dir)
	path := filepath.Join(dir, "deploy", "search.toml")
	code, out, errOut := runShipelle("init", "--config", path)
	if code != 0 || !strings.Contains(out, "Dockerfile: ok") || !strings.Contains(out, "wrote "+path+" for search on port 8080") {
		t.Fatalf("init --config: %d %q %q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "deploy", "app.toml")); err == nil {
		t.Fatal("init --config wrote deploy/app.toml")
	}
	if code, out, errOut := runShipelle("config", "--config", path); code != 0 || !strings.Contains(out, "name      search\n") {
		t.Fatalf("config of the written file: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := runShipelle("init", "--config", path); code != 1 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("init over an existing file: %d %q", code, errOut)
	}
	if code, out, errOut := runShipelle("init", "--config", "deploy/web.toml", "--name", "front"); code != 0 || !strings.Contains(out, "wrote deploy/web.toml for front on port 8080") {
		t.Fatalf("init --config --name: %d %q %q", code, out, errOut)
	}
}

func TestConfigCommandTags(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, appconfig.File), appconfig.Starter("web", 8080, "dev")+"\n[tags]\nteam = \"platform\"\ngroup = \"acme\"\n")
	code, out, errOut := runShipelle("config", "--dir", dir)
	if code != 0 || !strings.Contains(out, "tags      group:acme team:platform\n") {
		t.Fatalf("tags: code %d, %q %q", code, out, errOut)
	}
	code, out, _ = runShipelle("config", "--dir", dir, "--json")
	if code != 0 || !strings.Contains(out, `"tags": {`) || !strings.Contains(out, `"group": "acme"`) {
		t.Fatalf("tags json: code %d, %s", code, out)
	}
	writeFile(t, filepath.Join(dir, appconfig.File), appconfig.Starter("web", 8080, "dev")+"\n[tags]\nhealth = \"good\"\n")
	code, _, errOut = runShipelle("config", "--dir", dir)
	if code != 1 || !strings.Contains(errOut, "tags: health is a tag shipelle sets itself") {
		t.Fatalf("reserved tag: code %d, %q", code, errOut)
	}
}
