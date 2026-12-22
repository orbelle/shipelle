package appconfig

import (
	"strings"
	"testing"
)

const withIdentities = `version = 1
name = "box"
image = "box"
port = 8080
health = "/healthz"
identities = ["box-agent"]

[env.dev]
identities = ["box-agent", "dev_extra"]
`

func TestIdentities(t *testing.T) {
	cfg, err := Parse(withIdentities, "qa")
	if err != nil || len(cfg.Identities) != 1 || cfg.Identities[0] != "box-agent" {
		t.Fatalf("base: %v %v", cfg.Identities, err)
	}
	cfg, err = Parse(withIdentities, "dev")
	if err != nil || strings.Join(cfg.Identities, ",") != "box-agent,dev_extra" {
		t.Fatalf("override: %v %v", cfg.Identities, err)
	}
	cfg, err = Parse(strings.Replace(withIdentities, "identities = [\"box-agent\"]\n", "", 1), "qa")
	if err != nil || cfg.Identities != nil {
		t.Fatalf("none: %v %v", cfg.Identities, err)
	}
}

func TestIdentitiesRefused(t *testing.T) {
	for name, list := range map[string]string{
		"resource id": `["/subscriptions/s/resourceGroups/rg/providers/Microsoft.ManagedIdentity/userAssignedIdentities/box-agent"]`,
		"too short":   `["ab"]`,
		"bad start":   `["-box"]`,
		"duplicate":   `["box-agent", "box-agent"]`,
		"case twice":  `["box-agent", "Box-Agent"]`,
		"not a list":  `"box-agent"`,
	} {
		text := strings.Replace(withIdentities, `identities = ["box-agent"]`, "identities = "+list, 1)
		if _, err := Parse(text, "qa"); err == nil {
			t.Errorf("%s: accepted %s", name, list)
		}
	}
}
