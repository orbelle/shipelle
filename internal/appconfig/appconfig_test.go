package appconfig

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const valid = `version = 1
name = "orders"
image = "orders"
port = 8080
health = "/healthz"
cpu = 0.5
memory = "1Gi"
ingress = "external"
secrets = ["db-password"]
database = "orders"
redis = true

[scale]
min = 0
max = 2

[vars]
LOG_LEVEL = "info"
REGION = "west"

[env.dev.scale]
max = 5

[env.dev.vars]
LOG_LEVEL = "debug"

[env.qa]
ingress = "internal"
`

func TestSchemaCompiles(t *testing.T) {
	if _, err := Compile(); err != nil {
		t.Fatalf("schema does not compile: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(Schema, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatalf("schema dialect %v", doc["$schema"])
	}
	props := doc["properties"].(map[string]any)
	if v := props["version"].(map[string]any)["const"]; v != float64(1) {
		t.Fatalf("version const %v", v)
	}
	if _, ok := props["env"]; !ok {
		t.Fatal("schema has no env overrides")
	}
}

func TestLoadValid(t *testing.T) {
	cfg, err := Parse(valid, "qa")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "orders" || cfg.Port != 8080 || cfg.Health != "/healthz" || cfg.Scale.Max != 2 || cfg.Vars["LOG_LEVEL"] != "info" || !cfg.Redis {
		t.Fatalf("unexpected config %+v", cfg)
	}
}

func TestEnvOverride(t *testing.T) {
	cfg, err := Parse(valid, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Scale.Min != 0 || cfg.Scale.Max != 5 {
		t.Fatalf("scale override %+v", cfg.Scale)
	}
	if cfg.Vars["LOG_LEVEL"] != "debug" || cfg.Vars["REGION"] != "west" {
		t.Fatalf("vars override %+v", cfg.Vars)
	}
	if cfg.Ingress != "external" {
		t.Fatalf("dev took qa's ingress: %s", cfg.Ingress)
	}
	qa, err := Parse(valid, "qa")
	if err != nil {
		t.Fatal(err)
	}
	if qa.Ingress != "internal" || qa.Scale.Max != 2 {
		t.Fatalf("qa override %+v", qa)
	}
}

func TestAccessType(t *testing.T) {
	base := strings.Replace(valid, "ingress = \"external\"\n", "", 1)
	cases := []struct {
		name, text, env, want string
	}{
		{"default is private", base, "dev", Private},
		{"ingress external is public", valid, "dev", Public},
		{"ingress internal is internal", valid, "qa", Internal},
		{"access public", strings.Replace(base, "redis = true", "redis = true\naccess = \"public\"", 1), "dev", Public},
		{"access internal", strings.Replace(base, "redis = true", "redis = true\naccess = \"internal\"", 1), "dev", Internal},
		{"access private", strings.Replace(base, "redis = true", "redis = true\naccess = \"private\"", 1), "dev", Private},
		{"access wins over ingress", strings.Replace(valid, "redis = true", "redis = true\naccess = \"private\"", 1), "dev", Private},
		{"env override", base + "\n[env.prd]\naccess = \"internal\"\n", "prd", Internal},
	}
	for _, c := range cases {
		cfg, err := Parse(c.text, c.env)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := cfg.AccessType(); got != c.want {
			t.Errorf("%s: access %s, want %s", c.name, got, c.want)
		}
	}
	if _, err := Parse(strings.Replace(base, "redis = true", "redis = true\naccess = \"open\"", 1), "dev"); err == nil {
		t.Fatal("unknown access accepted")
	}
	starter, err := Parse(Starter("my-app", 3000, "dev"), "dev")
	if err != nil || starter.AccessType() != Private || starter.Access != Private {
		t.Fatalf("starter access %+v %v", starter, err)
	}
}

func TestHealthRequired(t *testing.T) {
	_, err := Parse(strings.Replace(valid, "health = \"/healthz\"\n", "", 1), "dev")
	if err == nil || !strings.Contains(err.Error(), "health") {
		t.Fatalf("missing health not refused: %v", err)
	}
	_, err = Parse(valid+"\n[env.prd]\nhealth = \"\"\n", "prd")
	if err == nil || !strings.Contains(err.Error(), "health") {
		t.Fatalf("override emptied health: %v", err)
	}
}

func TestUnknownFieldRefused(t *testing.T) {
	_, err := Parse(valid+"\nreplicas = 3\n", "dev")
	if err == nil || !strings.Contains(err.Error(), "replicas") {
		t.Fatalf("unknown field not refused: %v", err)
	}
	_, err = Parse(valid+"\n[env.prd]\nname = \"other\"\n", "prd")
	if err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("override of name not refused: %v", err)
	}
}

func TestBadValuesRefused(t *testing.T) {
	cases := map[string]string{
		"port":    strings.Replace(valid, "port = 8080", "port = 0", 1),
		"ingress": strings.Replace(valid, "ingress = \"external\"", "ingress = \"public\"", 1),
		"cpu":     strings.Replace(valid, "cpu = 0.5", "cpu = 0.3", 1),
		"memory":  strings.Replace(valid, "memory = \"1Gi\"", "memory = \"1GB\"", 1),
		"scale":   strings.Replace(valid, "min = 0", "min = 3", 1),
		"version": strings.Replace(valid, "version = 1", "version = 2", 1),
		"toml":    valid + "\nport = \n",
	}
	for field, text := range cases {
		if _, err := Parse(text, "qa"); err == nil {
			t.Errorf("%s: bad value accepted", field)
		}
	}
}

func TestScaleConcurrency(t *testing.T) {
	limited := strings.Replace(valid, "max = 2", "max = 2\nconcurrency = 50", 1)
	cfg, err := Parse(limited, "dev")
	if err != nil || cfg.Scale.Concurrency != 50 || cfg.Scale.Max != 5 {
		t.Fatalf("limit: %+v %v", cfg.Scale, err)
	}
	for _, bad := range []string{"0", "-1", "1.5"} {
		_, err := Parse(strings.Replace(limited, "concurrency = 50", "concurrency = "+bad, 1), "dev")
		if err == nil || !strings.Contains(err.Error(), "/scale/concurrency") {
			t.Errorf("concurrency %s: %v", bad, err)
		}
	}
}

func TestStarterIsValid(t *testing.T) {
	cfg, err := Parse(Starter("my-app", 3000, "dev"), "dev")
	if err != nil {
		t.Fatalf("starter invalid: %v", err)
	}
	if cfg.Name != "my-app" || cfg.Port != 3000 || cfg.Health == "" {
		t.Fatalf("starter %+v", cfg)
	}
}

func TestReleaseCommand(t *testing.T) {
	base := "version = 1\nname = \"web\"\nimage = \"web\"\nport = 8080\nhealth = \"/healthz\"\n"
	cfg, err := Parse(base+"\n[deploy]\nrelease_command = [\"/web\", \"migrate\"]\n", "dev")
	if err != nil || strings.Join(cfg.ReleaseCommand(), " ") != "/web migrate" {
		t.Fatalf("argv: %v %v", cfg.ReleaseCommand(), err)
	}
	if cfg, err := Parse(base, "dev"); err != nil || cfg.ReleaseCommand() != nil {
		t.Fatalf("none: %v %v", cfg.ReleaseCommand(), err)
	}
	cfg, err = Parse(base+"\n[deploy]\nrelease_command = [\"/web\", \"migrate\"]\n\n[env.dev.deploy]\nrelease_command = [\"/web\", \"migrate\", \"--dev\"]\n", "dev")
	if err != nil || strings.Join(cfg.ReleaseCommand(), " ") != "/web migrate --dev" {
		t.Fatalf("override: %v %v", cfg.ReleaseCommand(), err)
	}
	many := strings.Repeat("\"a\", ", 33)
	for name, text := range map[string]string{
		"a string":    "[deploy]\nrelease_command = \"/web migrate\"\n",
		"empty":       "[deploy]\nrelease_command = []\n",
		"empty item":  "[deploy]\nrelease_command = [\"/web\", \"\"]\n",
		"33 items":    "[deploy]\nrelease_command = [" + many + "]\n",
		"unknown key": "[deploy]\nstrategy = \"bluegreen\"\n",
	} {
		_, err := Parse(base+"\n"+text, "dev")
		var p Problems
		if !errors.As(err, &p) || !strings.Contains(err.Error(), "/deploy") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(t.TempDir(), "dev"); err != ErrNoFile {
		t.Fatalf("missing file: %v", err)
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy", "web.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(valid), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path, "dev")
	if err != nil || cfg.Name != "orders" {
		t.Fatalf("valid file: %+v %v", cfg, err)
	}
	missing := filepath.Join(dir, "deploy", "none.toml")
	_, err = LoadFile(missing, "dev")
	var nf *NoFileError
	if !errors.As(err, &nf) || nf.Path != missing || !errors.Is(err, fs.ErrNotExist) || err.Error() != "no "+missing+": run shipelle init --config "+missing {
		t.Fatalf("missing file: %v", err)
	}
	if err := os.WriteFile(path, []byte("version = 1\nname = \"Bad Name\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var p Problems
	if _, err := LoadFile(path, "dev"); !errors.As(err, &p) {
		t.Fatalf("invalid file: %v", err)
	}
	if err := os.WriteFile(path, []byte("not toml ="), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path, "dev"); !errors.As(err, &p) {
		t.Fatalf("not TOML: %v", err)
	}
}

func TestReadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.toml")
	if err := os.WriteFile(path, []byte(valid), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadFile(path)
	if err != nil || string(raw) != valid {
		t.Fatalf("read: %q %v", raw, err)
	}
	var nf *NoFileError
	if _, err := ReadFile(path + ".none"); !errors.As(err, &nf) {
		t.Fatalf("missing: %v", err)
	}
}

func TestNameFrom(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My_Data.API")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := NameFrom(dir); got != "my-data-api" {
		t.Fatalf("NameFrom %q", got)
	}
}

func TestCheckDockerfile(t *testing.T) {
	cases := []struct {
		name, text string
		want       []string
	}{
		{"good", "FROM golang AS build\nRUN go build\nFROM alpine\nUSER app\nEXPOSE 8080/tcp\n", nil},
		{"distroless nonroot", "FROM gcr.io/distroless/static:nonroot\nEXPOSE 8080\n", nil},
		{"root and wrong port", "FROM alpine\nEXPOSE 3000\n", []string{"EXPOSE 8080", "root"}},
		{"user reset by stage", "FROM a\nUSER app\nFROM b\nEXPOSE 8080\n", []string{"root"}},
		{"explicit root", "FROM a\nUSER 0:0\nEXPOSE 8080\n", []string{"root"}},
		{"no from", "EXPOSE 8080\nUSER app\n", []string{"no FROM"}},
	}
	for _, c := range cases {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		got := CheckDockerfile(dir, 8080)
		if len(got) != len(c.want) {
			t.Errorf("%s: problems %q, want %d", c.name, got, len(c.want))
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(got[i], w) {
				t.Errorf("%s: problem %q does not name %q", c.name, got[i], w)
			}
		}
	}
	if got := CheckDockerfile(t.TempDir(), 8080); len(got) != 1 || !strings.Contains(got[0], "no Dockerfile") {
		t.Fatalf("missing Dockerfile: %q", got)
	}
}

func TestPublishIsInternalOnly(t *testing.T) {
	base := "version = 1\nname = \"search-api\"\nimage = \"search-api\"\nport = 8080\nhealth = \"/healthz\"\n"
	cfg, err := Parse(base+"access = \"internal\"\npublish = true\n", "dev")
	if err != nil || !cfg.Publish || cfg.AccessType() != Internal {
		t.Fatalf("internal publish: %+v %v", cfg, err)
	}
	for _, access := range []string{"public", "private"} {
		if _, err := Parse(base+"access = \""+access+"\"\npublish = true\n", "dev"); err == nil || !strings.Contains(err.Error(), "a published API is internal only") {
			t.Errorf("%s publish: %v", access, err)
		}
	}
	if _, err := Parse(base+"publish = true\n", "dev"); err == nil {
		t.Error("publish with the default access (private) accepted")
	}
	if _, err := Parse(base+"access = \"internal\"\npublish = \"yes\"\n", "dev"); err == nil {
		t.Error("publish must be a boolean")
	}
	cfg, err = Parse(base+"access = \"internal\"\npublish = true\n[env.dev]\npublish = false\n", "dev")
	if err != nil || cfg.Publish {
		t.Fatalf("env override: %+v %v", cfg, err)
	}
}

func TestTags(t *testing.T) {
	text := valid + "\n[tags]\ngroup = \"acme\"\nteam = \"platform\"\n\n[env.dev.tags]\ngroup = \"acme-dev\"\n"
	cfg, err := Parse(text, "qa")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Tags) != 2 || cfg.Tags["group"] != "acme" || cfg.Tags["team"] != "platform" {
		t.Fatalf("tags %v", cfg.Tags)
	}
	dev, err := Parse(text, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if dev.Tags["group"] != "acme-dev" || dev.Tags["team"] != "platform" {
		t.Fatalf("dev tags %v", dev.Tags)
	}
	none, err := Parse(valid, "qa")
	if err != nil || none.Tags != nil {
		t.Fatalf("no tags: %v %v", none.Tags, err)
	}
	many := valid + "\n[tags]\n"
	for i := 0; i < 11; i++ {
		many += "k" + string(rune('a'+i)) + " = \"v\"\n"
	}
	for name, bad := range map[string]string{
		"upper key":   "[tags]\nGroup = \"acme\"\n",
		"upper value": "[tags]\ngroup = \"ACME\"\n",
		"space":       "[tags]\ngroup = \"two words\"\n",
		"colon":       "[tags]\ngroup = \"a:b\"\n",
		"empty":       "[tags]\ngroup = \"\"\n",
		"not string":  "[tags]\ngroup = 1\n",
	} {
		if _, err := Parse(valid+"\n"+bad, "dev"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := Parse(many, "dev"); err == nil {
		t.Error("11 tags accepted")
	}
	for _, k := range ReservedTags {
		_, err := Parse(valid+"\n[tags]\n"+k+" = \"yes\"\n", "dev")
		if err == nil || !strings.Contains(err.Error(), "tags: "+k+" is a tag shipelle sets itself") {
			t.Errorf("reserved %s: %v", k, err)
		}
	}
}
