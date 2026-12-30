package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheDocsDescribeAnAppsOwnDomain(t *testing.T) {
	for name, wants := range map[string][]string{
		"docs/install.md": {"| App certificates (custom, below) | The Container Apps environment |", "Microsoft.App/managedEnvironments/managedCertificates/write", "Microsoft.App/managedEnvironments/managedCertificates/delete"},
		"docs/SPEC.md":    {"shipelle certs add gives an app a domain of its own", "shipelle makes no DNS record"},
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
