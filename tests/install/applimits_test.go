package install

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func repoFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func limitsSection(t *testing.T, heading string) string {
	t.Helper()
	_, section, ok := strings.Cut(repoFile(t, "docs/design-app-limits.md"), "\n## "+heading+"\n")
	if !ok {
		t.Fatalf("docs/design-app-limits.md has no section %q", heading)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

func TestTheLimitsDesignCoversEveryRoute(t *testing.T) {
	for _, from := range []struct {
		file, heading string
		route         *regexp.Regexp
		least         int
	}{
		{"internal/server/server.go", "Every route of the server", regexp.MustCompile(`mux\.HandleFunc\("([^"]+)", `), 70},
		{"internal/front/front.go", "Every action of the dashboard", regexp.MustCompile(`mux\.Handle\("([^"]+)", `), 17},
	} {
		section := limitsSection(t, from.heading)
		routes := from.route.FindAllStringSubmatch(repoFile(t, from.file), -1)
		if len(routes) < from.least {
			t.Fatalf("found only %d routes in %s", len(routes), from.file)
		}
		for _, r := range routes {
			_, row, ok := strings.Cut(section, "\n| `"+r[1]+"` | ")
			if !ok {
				t.Errorf("no row for %s of %s", r[1], from.file)
				continue
			}
			row, _, _ = strings.Cut(row, "\n")
			cells := strings.Split(row, " | ")
			if len(cells) != 2 || !strings.HasPrefix(cells[0], "`internal/") || strings.Trim(cells[1], " |") == "" {
				t.Errorf("the row for %s lacks a file or what a limited entry may do", r[1])
			}
		}
	}
}

func TestTheLimitsDesignNamesFilesThatExist(t *testing.T) {
	for _, m := range regexp.MustCompile("`((?:internal|proto)/[a-z0-9_/]+\\.[a-z]+)`").FindAllStringSubmatch(repoFile(t, "docs/design-app-limits.md"), -1) {
		if _, err := os.Stat(filepath.Join("..", "..", m[1])); err != nil {
			t.Error(err)
		}
	}
}

func TestTheLimitsDesignSaysWhatIsBuilt(t *testing.T) {
	top, _, _ := strings.Cut(repoFile(t, "docs/design-app-limits.md"), "\n## ")
	if !strings.Contains(top, "**Only stories 1 to 9 of [the stories](#the-stories-in-order) are built.**") {
		t.Error("the top does not say which stories are built")
	}
}

func TestTheLimitsDesignFixesTheSetting(t *testing.T) {
	needLines(t, limitsSection(t, "The setting"), map[string][]string{
		"| `bob@example.com=deployer` |":    {"no limit"},
		"| `bob@example.com=deployer:web+":  {"`web` and `orders-api` only"},
		"- A name matches one app":          {"no patterns", "`web` does not match `web-admin`"},
		"The server does not start.":        {"code 2", "names the setting and the entry"},
		"- An entry without a colon":        {"exactly as today", "unset `SHIPELLE_SERVER_DEPLOYERS`"},
		"- No answer, page, registry token": {"no limited entry"},
	})
}

func TestTheLimitsDesignCoversWhatBelongsToNoApp(t *testing.T) {
	needLines(t, limitsSection(t, "What belongs to no single app"), map[string][]string{
		"| `shipelle release` |":                     {"Never"},
		"| Settings of the environment |":            {"company setting"},
		"| Global secrets |":                         {"Every app gets all of them"},
		"| Databases |":                              {"Does not create or attach"},
		"| Published services":                       {"without a limit"},
		"| App names that do not exist yet |":        {"Any other name is refused"},
		"| Sandboxes that shipelle did not deploy |": {"never changed"},
	})
	needLines(t, limitsSection(t, "Tokens"), map[string][]string{
		"3. **The maker is looked up on every call.**": {"inside the maker's limit"},
		"4. **It carries the limit of its maker.**":    {"`deploy/app.toml`", "registry"},
	})
}

func TestTheLimitsDesignSaysForEachWayOutWhetherItIsClosed(t *testing.T) {
	section := limitsSection(t, "Ways from an app inside to one outside")
	needLines(t, section, map[string][]string{
		"| Attaching a service":                            {"**Closed.**"},
		"| Volume |":                                       {"**Closed**"},
		"| A domain that an app outside has |":             {"**Closed**"},
		"| A domain that is meant for an app outside":      {"A record", "**Stays open**"},
		"| Database, by attaching |":                       {"**Closed.**"},
		"| Database, by an app that is made again":         {"cannot sign in", "only when it belongs to the present identity of the app", "**Closed.**"},
		"| An identity of the operator":                    {"**Closed**"},
		"| The pull identity |":                            {"**Closed**", "`2025-01-01`"},
		"| Another app's image":                            {"**Closed**"},
		"| The environment's network |":                    {"**Stays open.**"},
		"| The repository of an app inside, by destroying": {"by tag or by digest", "**Closed.**"},
		"2. **The repository stays":                        {"by tag or by digest", "shared image"},
	})
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "| Way |") {
			continue
		}
		if !strings.Contains(line, "**Closed") && !strings.Contains(line, "**Stays open") && !strings.Contains(line, "**Depends on") {
			t.Errorf("no answer in %q", line)
		}
	}
}

func TestTheLimitsDesignSaysHowTheRegistryIsLimited(t *testing.T) {
	section := limitsSection(t, "The registry sign-in")
	needLines(t, section, map[string][]string{
		"| `apps/<app>`, for each app inside |": {"`content/write`"},
		"| Each shared image |":                 {"`content/read`"},
		"**None beyond those of today.**":       {"Registry token issuer"},
		"- An app token can read them":          {"`shipelle-app-<app>-push`", "never use a `shipelle-limit-` scope map"},
		"- So destroying an app still ends":     {"`dropAppScopeMap`", "no sign-in of anyone else"},
	})
	for _, line := range strings.Split(section, "\n") {
		if strings.HasPrefix(line, "| Each shared image |") && strings.Contains(line, "content/write") {
			t.Error("a limited entry may write a shared image")
		}
	}
}

func TestTheLimitsDesignMarksWhatIsOpen(t *testing.T) {
	needLines(t, limitsSection(t, "Not verified"), map[string][]string{
		"| Point |": {"Settled by"},
		"| Whether setting it on a running app starts a new revision": {"By Azure's documents", "in a real environment"},
		"| That Azure lets the server list the owners":                {"By Azure's documents", "in a real environment"},
		"| Whether a later change":                                    {"By Azure's documents", "in a real environment"},
	})
	for _, line := range strings.Split(limitsSection(t, "Decisions for the owner"), "\n") {
		if cells := strings.Split(line, " | "); strings.HasPrefix(line, "| ") && (len(cells) != 3 || cells[1] == "") {
			t.Errorf("no recommendation in %q", line)
		}
	}
}

func TestTheLimitsDesignEndsWithTheStories(t *testing.T) {
	_, last, _ := strings.Cut(repoFile(t, "docs/design-app-limits.md"), "\n## The stories, in order\n")
	if last == "" || strings.Contains(last, "\n## ") {
		t.Fatal("the stories are not the last section")
	}
	needLines(t, last, map[string][]string{
		"Each can be released alone.": {"Do not use them to separate teams"},
		"1. ":                         {"**"},
		"10. ":                        {"Only then", "a limit separates teams", "real environment"},
	})
}
