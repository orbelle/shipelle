package install

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const publishDesign = "docs/design-publish.md"

func publishSection(t *testing.T, heading string) string {
	t.Helper()
	_, section, ok := strings.Cut(repoFile(t, publishDesign), "\n## "+heading+"\n")
	if !ok {
		t.Fatalf("%s has no section %q", publishDesign, heading)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

func publishRows(t *testing.T, section string, cells int) [][]string {
	t.Helper()
	var rows [][]string
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		row := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "| "), " |"), " | ")
		if len(row) != cells || slices.Contains(row, "") {
			t.Errorf("not %d filled cells in %q", cells, line)
		}
		rows = append(rows, row)
	}
	if len(rows) < 2 {
		t.Fatal("no table")
	}
	return rows[1:]
}

func TestThePublishDesignSaysHowItWorksToday(t *testing.T) {
	section := publishSection(t, "How it works today")
	needLines(t, section, map[string][]string{
		"| Publish |":           {"`internal/server/services.go`", "`internal/server/deploy.go`"},
		"| Audience |":          {"`api://<tenant id>/<prefix><app>`", "`internal/server/data.go`"},
		"| Attach |":            {"`<SERVICE>_AUDIENCE`", "`internal/server/services.go`"},
		"| Call |":              {"managed identity", "`examples/data/main.go`"},
		"| Check |":             {"`oid`", "`GET /v1/data/attachments`", "`internal/server/services.go`"},
		"| Proxy |":             {"`X-Shipelle-As-Principal`", "`internal/server/proxy.go`"},
		"**The step that needs": {"a person with rights in Entra", "for each service", "single-tenant application"},
	})
	publishRows(t, section, 3)
	for _, m := range regexp.MustCompile("`((?:internal|examples)/[a-z0-9_/]+\\.[a-z]+)`").FindAllStringSubmatch(repoFile(t, publishDesign), -1) {
		if _, err := os.Stat(filepath.Join("..", "..", m[1])); err != nil {
			t.Error(err)
		}
	}
}

func TestThePublishDesignComparesTheWays(t *testing.T) {
	section := publishSection(t, "The ways compared")
	needLines(t, section, map[string][]string{
		"- **A. ": {"as fly.io does"},
		"- **B. ": {"One Entra application for all services"},
		"- **C. ": {"The server makes the Entra application"},
		"| What can a service tell about its caller? |":                                {"The environment, the app"},
		"| What could a service that is taken over do with the tokens that it gets? |": {"10 minutes", "Call every other service"},
		"| Which rights are needed? |":                                                 {"`Application.ReadWrite.OwnedBy`"},
		"| What does a published service have to change? |":                            {"second issuer"},
	})
	publishRows(t, section, 4)
}

func TestThePublishDesignRecommendsTheWayOfFly(t *testing.T) {
	section := publishSection(t, "The recommendation")
	needLines(t, section, map[string][]string{
		"**A, the way of fly.io.**": {"Nothing in Azure speaks against it", "one Entra application for each environment"},
	})
	_, differences, ok := strings.Cut(section, "\n### The differences that are left from fly.io\n")
	if !ok {
		t.Fatal("the differences are not named")
	}
	publishRows(t, differences, 3)
	needLines(t, publishSection(t, "How the services of today go on, and how each moves"), map[string][]string{
		"**Nothing has to move.**":                     {"`publish = true` keeps its meaning"},
		"   - It accepts both issuers":                 {"Entra's", "the server's keys"},
		"   - It asks `GET /v1/data/attachments`":      {"`POST /v1/tokens/oidc`", "step 6 deletes"},
		"3. **The service** is deployed again":         {"`publish = \"oidc\"`", "without the two headers"},
		"4. **Each app":                                {"`<SERVICE>_ISSUER`", "stay the same"},
		"6. **Someone":                                 {"no longer asks Entra for a token"},
		"**The way back**":                             {"the proxy would go on"},
		"2. The service is deployed with that version": {"`publish = true`", "the two headers again"},
		"3. Each app that calls it is deployed again":  {"takes `<SERVICE>_ISSUER` away"},
	})
	needLines(t, section, map[string][]string{
		"2. **An app asks for a token**":      {"needs no `X-Shipelle-Client`", "`internal/server/clientmark.go`"},
		"6. **Each app is told which service": {"`<SERVICE>_ISSUER`", "`shipelle attach` and each deploy"},
	})
	limit := publishSection(t, "What it means for the access limit")
	publishRows(t, limit, 2)
	needLines(t, limit, map[string][]string{
		"| Asking for a token without being attached |": {"**Stays open**"},
		"| The new route": {"No entry of the list"},
	})
	needLines(t, publishSection(t, "What it means for shipelle proxy"), map[string][]string{
		"- **For a service with": {"signs a token", "`person`"},
		"- **For any other":      {"as today"},
	})
}

func TestThePublishDesignMarksWhatIsOpen(t *testing.T) {
	needLines(t, publishSection(t, "Not verified"), map[string][]string{"| Point |": {"Settled by"}})
	publishRows(t, publishSection(t, "Not verified"), 3)
}

func TestThePublishDesignEndsWithTheDecisionsAndTheStories(t *testing.T) {
	needLines(t, publishSection(t, "Decisions for the owner"), map[string][]string{
		"| Decision |":            {"Recommendation"},
		"| Which way is built? |": {"A, the way of fly.io"},
	})
	publishRows(t, publishSection(t, "Decisions for the owner"), 3)
	_, last, _ := strings.Cut(repoFile(t, publishDesign), "\n## The stories, in order\n")
	if last == "" || strings.Contains(last, "\n## ") {
		t.Fatal("the stories are not the last section")
	}
	needLines(t, last, map[string][]string{
		"Each can be released alone.": {"`publish = \"oidc\"`"},
		"1. **":                       {"issuer"},
		"2. **":                       {"`X-Shipelle-Client`"},
		"4. **":                       {"`<SERVICE>_ISSUER`"},
		"5. **":                       {"`DATA_ISSUER`"},
		"6. **":                       {"real environment"},
	})
}
