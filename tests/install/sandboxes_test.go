package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheDocsNameTheSandboxSettingAndItsRight(t *testing.T) {
	for _, name := range []string{"settings.md", "install.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "docs", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"| `SHIPELLE_SERVER_SANDBOX_GROUPS` |", "Microsoft.App/sandboxGroups/sandboxes/read", "one data action", "Container Apps SandboxGroup Data Owner",
			"also permits creating, deleting and running commands in sandboxes",
		} {
			if want == "one data action" && name == "settings.md" {
				want = "a custom role with only the data action"
			}
			if !strings.Contains(string(b), want) {
				t.Errorf("docs/%s lacks %q", name, want)
			}
		}
	}
}
