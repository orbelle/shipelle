package install

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const sourcesDesign = "docs/design-data-sources.md"

func sourcesSection(t *testing.T, heading string) string {
	t.Helper()
	_, section, ok := strings.Cut(repoFile(t, sourcesDesign), "\n## "+heading+"\n")
	if !ok {
		t.Fatalf("%s has no section %q", sourcesDesign, heading)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

func TestTheDataSourcesDesignSaysThatNothingIsBuiltAndNamesFilesThatExist(t *testing.T) {
	doc := repoFile(t, sourcesDesign)
	top, _, _ := strings.Cut(doc, "\n## ")
	if !strings.Contains(top, "**Nothing in this document is built.**") {
		t.Error("the top does not say that nothing is built")
	}
	files := regexp.MustCompile("`((?:internal|examples)/[a-z0-9_/]+(?:\\.[a-z]+)?)`").FindAllStringSubmatch(doc, -1)
	if len(files) < 10 {
		t.Fatalf("found only %d files", len(files))
	}
	for _, m := range files {
		if _, err := os.Stat(filepath.Join("..", "..", m[1])); err != nil {
			t.Error(err)
		}
	}
}

func TestTheDataSourcesDesignAnswersEachQuestionOnce(t *testing.T) {
	for heading, fact := range map[string]string{
		"1. What an app says of itself":                      "`POST /v1/data-sources`",
		"2. How the server knows the app":                    "managed identity",
		"3. What happens over the life of an app":            "`internal/server/dashsources.go`",
		"4. Where the list is read":                          "`shipelle data-sources list`",
		"5. What becomes of publish = true and the register": "one register",
		"6. How fly.io does it":                              "the platform says it",
		"7. An app that cannot be changed":                   "`[data_source]`",
	} {
		section := sourcesSection(t, heading)
		if n := strings.Count(section, "**Recommendation:**"); n != 1 {
			t.Errorf("%q has %d recommendations", heading, n)
		}
		needLines(t, section, map[string][]string{"**Recommendation:**": {fact}})
	}
}

func TestTheDataSourcesDesignSaysWhatAnAppSends(t *testing.T) {
	section := sourcesSection(t, "1. What an app says of itself")
	publishRows(t, section, 3)
	needLines(t, section, map[string][]string{
		"| `name` |":                {"the identity proves"},
		"| `kind` |":                {"what it is"},
		"| `address` |":             {"must be the app's own"},
		"| `holds` |":               {"What data"},
		"| `example` |":             {"never an address or a key"},
		"| `sign_in` |":             {"`identity`, `key` or `none`"},
		"| `settings` |":            {"Names only", "no field for a value"},
		"**Never a secret value.**": {"refused", "never the value"},
	})
}

func TestTheDataSourcesDesignLetsAnAppRegisterOnlyItself(t *testing.T) {
	needLines(t, sourcesSection(t, "2. How the server knows the app"), map[string][]string{
		"**Recommendation:**":       {"one for each environment", "No app needs a step in Entra"},
		"4. **The identity decides": {"never the body", "registers only itself"},
	})
}

func TestTheDataSourcesDesignCoversTheLifeOfAnApp(t *testing.T) {
	section := sourcesSection(t, "3. What happens over the life of an app")
	publishRows(t, section, 2)
	needLines(t, section, map[string][]string{
		"| The app starts again |":                      {"the same again"},
		"| It has several copies |":                     {"one entry"},
		"| It is deployed anew |":                       {"the revision that serves"},
		"| It is stopped |":                             {"`stopped`"},
		"| It is destroyed |":                           {"gone at the next reading"},
		"| The server cannot be reached at the start |": {"**The app starts all the same.**", "in the background"},
	})
}

func TestTheDataSourcesDesignKeepsWhatAppsOfTodayDo(t *testing.T) {
	needLines(t, sourcesSection(t, "4. Where the list is read"), map[string][]string{
		"| `postgres` |":                 {"`DATABASE_URL`"},
		"| `redis` |":                    {"`REDIS_URL`"},
		"| `bucket` |":                   {"`BUCKET_NAME`"},
		"| `data-set` |":                 {"`DATA_URL`"},
		"| The Data sources page |":      {"The same list"},
		"| `shipelle help data-sources`": {"before you guess"},
	})
	needLines(t, sourcesSection(t, "5. What becomes of publish = true and the register"), map[string][]string{
		"- **The commands of today stay:**": {"`shipelle services list`", "`shipelle data list`", "`shipelle attach`"},
		"- **An app of today changes":       {"stay"},
	})
}

func TestTheDataSourcesDesignDraftsTheRowForTheSpec(t *testing.T) {
	section := sourcesSection(t, "6. How fly.io does it")
	if rows := publishRows(t, section, 3); len(rows) != 1 {
		t.Errorf("%d rows are drafted", len(rows))
	}
	needLines(t, section, map[string][]string{
		"| Fly.io | Shipelle | Why |": nil,
		"| The TXT record":            {"`_apps.internal`", "`shipelle data-sources list`"},
	})
}

func TestTheDataSourcesDesignEndsWithTheStories(t *testing.T) {
	needLines(t, sourcesSection(t, "Who may do what"), map[string][]string{
		"This design adds no rule": {"who may reach what", "nothing for one app"},
	})
	_, last, _ := strings.Cut(repoFile(t, sourcesDesign), "\n## The stories, in order\n")
	if last == "" || strings.Contains(last, "\n## ") {
		t.Fatal("the stories are not the last section")
	}
	needLines(t, last, map[string][]string{
		"1. **": {"useful alone", "`--json`"},
		"2. **": {"`[data_source]`"},
		"4. **": {"`POST /v1/data-sources`"},
		"6. **": {"real environment"},
	})
}
