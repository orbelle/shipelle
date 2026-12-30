package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func settingsDoc(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", SettingsDoc))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func docSection(doc, heading string) string {
	_, rest, ok := strings.Cut(doc, "\n## "+heading+"\n")
	if !ok {
		return ""
	}
	section, _, _ := strings.Cut(rest, "\n## ")
	return section
}

var docRow = regexp.MustCompile("(?m)^\\| `([A-Z][A-Z0-9_]+)`(?:, `([A-Z][A-Z0-9_]+)`)? \\| [^|]*[a-z][^|]*\\|")

func documented(section string) map[string]bool {
	out := map[string]bool{}
	for _, m := range docRow.FindAllStringSubmatch(section, -1) {
		out[m[1]] = true
		if m[2] != "" {
			out[m[2]] = true
		}
	}
	return out
}

func TestSettingsDocListsEverySettingWithItsMeaning(t *testing.T) {
	t.Parallel()
	doc := settingsDoc(t)
	read := map[string]bool{}
	if _, err := ConfigFromEnv(func(k string) string { read[k] = true; return "" }); err == nil {
		t.Fatal("an empty environment started")
	}
	if len(read) < 20 {
		t.Fatalf("recorded only %d settings", len(read))
	}
	all := documented(doc)
	for k := range read {
		if !all[k] {
			t.Errorf("%s reads %s, which has no row with its meaning", SettingsDoc, k)
		}
	}
	required := documented(docSection(doc, "Required"))
	for _, k := range RequiredSettings() {
		if !required[k] {
			t.Errorf("required setting %s is not in the Required table of %s", k, SettingsDoc)
		}
	}
	for k := range required {
		if !strings.Contains(strings.Join(RequiredSettings(), ","), k) {
			t.Errorf("%s lists %s as required, but the server does not require it", SettingsDoc, k)
		}
	}
	if !documented(docSection(doc, "Optional"))["SHIPELLE_SERVER_CLERK_SECRET_NAME"] {
		t.Error("the Key Vault reference model is not documented")
	}
}
