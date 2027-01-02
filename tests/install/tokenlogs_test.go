package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSpecSaysWhyADeployTokenReadsNoLogsByDefault(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, list, ok := strings.Cut(string(b), "\n## Fly.io is the reference\n")
	if !ok {
		t.Fatal("docs/SPEC.md has no section Fly.io is the reference")
	}
	list, _, _ = strings.Cut(list, "\n## ")
	needLines(t, list, map[string][]string{
		"| fly tokens create deploy": {"by default", "fly tokens attenuate", "only when that is chosen as it is created", "--logs", "A log can hold data of customers"},
	})
}
