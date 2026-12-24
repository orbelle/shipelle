package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func guardSection(t *testing.T, heading string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, guarded, ok := strings.Cut(string(b), "\n## Guarded environments\n")
	if !ok {
		t.Fatal("docs/SPEC.md has no section Guarded environments")
	}
	guarded, _, _ = strings.Cut(guarded, "\n## ")
	_, section, ok := strings.Cut(guarded, "\n### "+heading+"\n")
	if !ok {
		t.Fatalf("Guarded environments has no section %q", heading)
	}
	section, _, _ = strings.Cut(section, "\n### ")
	return section
}

func needLines(t *testing.T, section string, want map[string][]string) {
	t.Helper()
	for start, facts := range want {
		found := false
		for _, line := range strings.Split(section, "\n") {
			if !strings.HasPrefix(line, start) {
				continue
			}
			found = true
			for _, fact := range facts {
				if !strings.Contains(line, fact) {
					t.Errorf("the line %q lacks %q", start, fact)
				}
			}
		}
		if !found {
			t.Errorf("no line starts %q", start)
		}
	}
}

func TestSpecSaysHowADigestIsProvedHealthy(t *testing.T) {
	needLines(t, guardSection(t, "The proof that a digest was healthy"), map[string][]string{
		"| What is the evidence? |": {"signed statement", "the app", "the image digest", "when it ends"},
		"| Who makes it? |":         {"The server of the environment before the guarded one", "healthy"},
		"| How is it verified? |":   {"signature", "public key", "has not ended"},
		"| When does it end? |":     {"24 hours after it was made"},
	})
}

func TestSpecSaysHowADeployIsApproved(t *testing.T) {
	needLines(t, guardSection(t, "The approval"), map[string][]string{
		"- **Request.**":          {"shipelle deploy", "asks nothing and does not wait", "--json"},
		"- **Who may approve.**":  {"Any other person", "a deployer or an admin", "refuses the person who asked", "a token and an agent"},
		"- **How.**":              {"shipelle approve ID", "without a prompt"},
		"- **What is recorded.**": {"who asked", "the digest", "who answered", "when"},
	})
}

func TestSpecSaysHowTheGuardIsPassedInAnEmergency(t *testing.T) {
	needLines(t, guardSection(t, "An emergency"), map[string][]string{
		"- The guard can be passed": {"one deploy of one app"},
		"- Only a person named as":  {"an admin of the guarded environment", "without a proof or an approval"},
		"- The admin runs":          {"--emergency", "--reason", "no prompt"},
		"- The server records who":  {"when", "the digest", "the reason", "no proof and no approval"},
	})
}
