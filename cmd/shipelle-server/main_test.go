package main

import (
	"os"
	"path/filepath"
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

func startLog(t *testing.T, people string) string {
	t.Helper()
	set := map[string]string{"SHIPELLE_SERVER_DEPLOYERS": people}
	for _, name := range server.RequiredSettings() {
		set[name] = "x"
	}
	set["SHIPELLE_SERVER_ADDR"] = "no-port"
	path := filepath.Join(t.TempDir(), "log")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = stdout }()
	var stderr strings.Builder
	if code := run(func(k string) string { return set[k] }, &stderr); code != 1 || !strings.Contains(stderr.String(), "no-port") {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunLogsWhatEveryoneMayDoWithoutAList(t *testing.T) {
	want := "SHIPELLE_SERVER_DEPLOYERS is unset: " + server.EveryoneMay
	if log := startLog(t, ""); !strings.Contains(log, want) {
		t.Errorf("the log does not say %q:\n%s", want, log)
	}
	if log := startLog(t, "ann@example.com=admin"); strings.Contains(log, "SHIPELLE_SERVER_DEPLOYERS") {
		t.Errorf("the log speaks of an unset list:\n%s", log)
	}
}
