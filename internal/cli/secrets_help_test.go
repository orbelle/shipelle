package cli

import (
	"strings"
	"testing"
)

func TestHelpSecretsNamesExportRoutes(t *testing.T) {
	text := topicText("secrets")
	for _, want := range []string{"shipelle secrets export", "--reveal", "--format dotenv", "SHIPELLE_NO_REVEAL", "**Backup:**", "**Infisical to shipelle:**", "**Shipelle to Infisical:**", "--scope secrets", "infisical export", "shipelle secrets import"} {
		if !strings.Contains(text, want) {
			t.Errorf("shipelle help secrets lacks %q", want)
		}
	}
}
