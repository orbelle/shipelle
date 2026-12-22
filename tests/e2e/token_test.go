package e2e

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTokenScript(t *testing.T) {
	for _, tool := range []string{"bash", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	script, err := filepath.Abs("token_test.sh")
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", script).CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatalf("tests/e2e/token_test.sh: %v", err)
	}
}
