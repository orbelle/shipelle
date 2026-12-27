package e2e

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTokenScript(t *testing.T) {
	runScript(t, "token_test.sh", "bash", "sha256sum")
}

func TestEventsScript(t *testing.T) {
	runScript(t, "events_test.sh", "bash", "awk")
}

func runScript(t *testing.T, name string, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	script, err := filepath.Abs(name)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", script).CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatalf("tests/e2e/%s: %v", name, err)
	}
}
