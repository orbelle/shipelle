package appconfig

import (
	"strings"
	"testing"
)

const mountBase = `version = 1
name = "web"
image = "web"
port = 8080
health = "/healthz"
`

func TestMounts(t *testing.T) {
	cfg, err := Parse(mountBase+`
[[mounts]]
source = "data"
destination = "/data"

[[mounts]]
source = "cache2"
destination = "/var/cache/app"
`, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Mounts) != 2 || cfg.Mounts[0] != (Mount{Source: "data", Destination: "/data"}) || cfg.Mounts[1] != (Mount{Source: "cache2", Destination: "/var/cache/app"}) {
		t.Fatalf("mounts: %+v", cfg.Mounts)
	}
	over, err := Parse(mountBase+`
[[mounts]]
source = "data"
destination = "/data"

[env.dev]
mounts = [{ source = "devdata", destination = "/srv" }]
`, "dev")
	if err != nil || len(over.Mounts) != 1 || over.Mounts[0].Source != "devdata" {
		t.Fatalf("env override: %+v %v", over.Mounts, err)
	}
	if none, err := Parse(mountBase, "dev"); err != nil || none.Mounts != nil {
		t.Fatalf("no mounts: %+v %v", none.Mounts, err)
	}
}

func TestMountsRefused(t *testing.T) {
	mount := func(src, dst string) string {
		return "\n[[mounts]]\nsource = \"" + src + "\"\ndestination = \"" + dst + "\"\n"
	}
	six := ""
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		six += mount(n, "/"+n)
	}
	for name, c := range map[string]struct{ text, want string }{
		"duplicate source":      {mount("data", "/a") + mount("data", "/b"), "mounted twice"},
		"duplicate destination": {mount("data", "/a") + mount("logs", "/a"), "given twice"},
		"root":                  {mount("data", "/"), "mounts"},
		"secrets":               {mount("data", "/mnt/secrets"), "secrets"},
		"under secrets":         {mount("data", "/mnt/secrets/x"), "secrets"},
		"dot dot":               {mount("data", "/data/../etc"), "clean absolute path"},
		"relative":              {mount("data", "data"), "mounts"},
		"trailing slash":        {mount("data", "/data/"), "clean absolute path"},
		"bad source":            {mount("my-data", "/data"), "mounts"},
		"upper source":          {mount("Data", "/data"), "mounts"},
		"long source":           {mount("abcdefghijklmnop", "/data"), "mounts"},
		"six":                   {six, "mounts"},
		"no destination":        {"\n[[mounts]]\nsource = \"data\"\n", "mounts"},
		"unknown field":         {mount("data", "/data") + "size = 1\n", "mounts"},
	} {
		_, err := Parse(mountBase+c.text, "dev")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheckVolume(t *testing.T) {
	for _, ok := range []string{"data", "d", "a1", "abcdefghijklmno"} {
		if err := CheckVolume(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "1a", "Data", "my-data", "my_data", "abcdefghijklmnop", "data/x"} {
		if CheckVolume(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
