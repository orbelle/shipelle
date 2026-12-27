package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheDocsDescribeTheTypeSandbox(t *testing.T) {
	rights := []string{
		"Microsoft.App/sandboxGroups/sandboxes/write", "Microsoft.App/sandboxGroups/sandboxes/delete", "Microsoft.App/sandboxGroups/diskimages/read",
		"Microsoft.App/sandboxGroups/diskimages/write", "Microsoft.App/sandboxGroups/diskimages/delete", `type = "sandbox"`, "SHIPELLE_SERVER_SANDBOX_GROUPS",
	}
	for name, wants := range map[string][]string{
		"docs/SPEC.md":                       {"type sandbox", "refused by name", "The old sandbox is removed after that", "a program that has ended leaves the sandbox running", "never suspended"},
		"docs/settings.md":                   append(rights, "carry the pull identity"),
		"docs/install.md":                    append(rights, "The pull identity assigned to it", "only for apps with `type = \"sandbox\"`"),
		"internal/cli/docs/deploy.md":        {`type = "sandbox"`, "suspend_after", "0.25 to 16 cores", "Running also when the program in it has ended", "`port`, `health`, `scale`, `access`", "SHIPELLE_SERVER_SANDBOX_GROUPS"},
		"internal/appconfig/app.schema.json": {`"type"`, `"suspend_after"`, "an Azure sandbox in the environment's sandbox group"},
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s lacks %q", name, want)
			}
		}
	}
}
