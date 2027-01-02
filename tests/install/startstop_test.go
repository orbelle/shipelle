package install

import (
	"strings"
	"testing"
)

func TestTheDocumentsDescribeAStartStopToken(t *testing.T) {
	spec := repoFile(t, "docs/SPEC.md")
	_, list, ok := strings.Cut(spec, "\n## Fly.io is the reference\n")
	if !ok {
		t.Fatal("docs/SPEC.md has no section Fly.io is the reference")
	}
	list, _, _ = strings.Cut(list, "\n## ")
	needLines(t, list, map[string][]string{
		"| No fly tokens create command": {"fly tokens create org", "fly tokens attenuate", "--scope start-stop", "shipelle destroy takes one off"},
	})
	_, access, _ := strings.Cut(spec, "\n## Access\n")
	access, _, _ = strings.Cut(access, "\n## ")
	needLines(t, access, map[string][]string{
		"- A program that only starts and stops apps": {"the only scope that takes more than one app", "refused with 403", "the id of the token"},
	})
	needLines(t, repoFile(t, "docs/design-app-limits.md"), map[string][]string{
		"| `GET /v1/apps` ":                      {"start-stop token"},
		"| `POST /v1/apps/{app}/tokens` ":        {"start-stop token"},
		"| `GET /v1/apps/{app}/tokens` ":         {"start-stop token"},
		"| `DELETE /v1/apps/{app}/tokens/{id}` ": {"start-stop token"},
	})
	if notes := repoFile(t, "docs/releases.md"); !strings.Contains(notes, "--scope start-stop") || !strings.Contains(notes, "Before you go back to v0.12.0, revoke each start-stop token") {
		t.Error("docs/releases.md does not say what a start-stop token changes and what going back does")
	}
}
