package main

import (
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/server"
)

func TestRunRefusesToStartNamingEveryMissingSetting(t *testing.T) {
	var stderr strings.Builder
	if code := run(func(string) string { return "" }, &stderr); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr.String())
	}
	out := stderr.String()
	for _, name := range server.RequiredSettings() {
		if !strings.Contains(out, name) {
			t.Errorf("the refusal does not name %s: %s", name, out)
		}
	}
	if !strings.Contains(out, server.SettingsDoc) {
		t.Errorf("the refusal does not point at %s: %s", server.SettingsDoc, out)
	}
}

func TestRunNamesOnlyTheMissingSettings(t *testing.T) {
	set := map[string]string{}
	for _, name := range server.RequiredSettings() {
		set[name] = "x"
	}
	set["SHIPELLE_SERVER_PUBLIC_URL"] = ""
	set["SHIPELLE_SERVER_REGISTRY"] = ""
	var stderr strings.Builder
	if code := run(func(k string) string { return set[k] }, &stderr); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr.String())
	}
	out := stderr.String()
	if !strings.Contains(out, "SHIPELLE_SERVER_PUBLIC_URL, SHIPELLE_SERVER_REGISTRY") {
		t.Errorf("the refusal does not name both missing settings: %s", out)
	}
	if strings.Contains(out, "SHIPELLE_SERVER_VAULT_URL") {
		t.Errorf("the refusal names a setting that is set: %s", out)
	}
}
