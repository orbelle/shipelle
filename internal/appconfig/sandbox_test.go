package appconfig

import (
	"strings"
	"testing"
	"time"
)

const sandboxFile = `version = 1
name = "worker"
type = "sandbox"
image = "worker"
`

func TestASandboxNeedsNoSettingOfAContainerApp(t *testing.T) {
	cfg, err := Parse(sandboxFile+"cpu = 16\nmemory = \"32Gi\"\n[sandbox]\nsuspend_after = \"2h\"\n", "dev")
	if err != nil || !cfg.IsSandbox() || cfg.CPU != 16 || cfg.SuspendAfter() != 2*time.Hour {
		t.Fatalf("%+v %v", cfg, err)
	}
	if cfg, err = Parse(sandboxFile, "dev"); err != nil || cfg.SuspendAfter() != 0 {
		t.Fatalf("%+v %v", cfg, err)
	}
}

func TestOneFileIsAContainerAppAndASandbox(t *testing.T) {
	text := "version = 1\nname = \"worker\"\nimage = \"worker\"\n[env.dev]\ntype = \"sandbox\"\ncpu = 8\n[env.prod]\nport = 8080\nhealth = \"/healthz\"\naccess = \"internal\"\n"
	dev, err := Parse(text, "dev")
	if err != nil || !dev.IsSandbox() || dev.CPU != 8 {
		t.Errorf("dev: %+v %v", dev, err)
	}
	prod, err := Parse(text, "prod")
	if err != nil || prod.IsSandbox() || prod.Port != 8080 || prod.AccessType() != Internal {
		t.Errorf("prod: %+v %v", prod, err)
	}
}

func TestTheTypeRefusesWhatItDoesNotHave(t *testing.T) {
	container := "version = 1\nname = \"web\"\nimage = \"web\"\nport = 80\nhealth = \"/\"\n"
	for text, want := range map[string]string{
		"access = \"private\"\n" + sandboxFile:                                                 "access: only a container app has this setting",
		sandboxFile + "[scale]\nmin = 1\n":                                                     "scale: only a container app has this setting",
		sandboxFile + "[env.dev]\nport = 80\n":                                                 "port: only a container app has this setting",
		sandboxFile + "[[mounts]]\nsource = \"d\"\ndestination = \"/d\"\n":                     "mounts: only a container app has this setting",
		sandboxFile + "[tags]\nshipelle-app = \"x\"\n":                                         "tags: shipelle-app starts with shipelle-",
		sandboxFile + "[sandbox]\nsuspend_after = \"soon\"\n":                                  "suspend_after",
		sandboxFile + "[sandbox]\nsuspend_after = \"0s\"\n":                                    "suspend_after",
		"cpu = 17\n" + sandboxFile:                                                             "cpu",
		"type = \"job\"\n" + container:                                                         "type",
		"cpu = 5\n" + container:                                                                "cpu: 5 is above 4",
		container + "[sandbox]\nsuspend_after = \"5m\"\n":                                      "sandbox: only type sandbox has these settings",
		"version = 1\ntype = \"container\"\nname = \"web\"\nimage = \"web\"\nhealth = \"/\"\n": "port: is missing",
	} {
		if _, err := Parse(text, "dev"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\ngives %v, want %q", text, err, want)
		}
	}
}
