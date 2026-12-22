package agentcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsNameTheAgentBrowserCheck(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "settings.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, want := range []string{"scripts/agent-browse.sh https://shipelle.example.com <app>", "tests/e2e/browser/live/agent.spec.ts", "SHIPELLE_AGENT_HEADER_FILE", "Secrets table read-only", "not in production"} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/settings.md lacks %q", want)
		}
	}
}
