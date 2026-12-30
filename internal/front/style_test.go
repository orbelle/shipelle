package front

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

type cssRule struct {
	selectors []string
	decls     map[string]string
}

func readStylesheet(t *testing.T) (string, []cssRule) {
	t.Helper()
	b, err := fs.ReadFile(dashFiles, "static/site.css")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Contains(src, "@") || strings.Contains(src, "/*") {
		t.Fatal("site.css has an at-rule or a comment: one flat global sheet expected")
	}
	var rules []cssRule
	for _, block := range strings.Split(src, "}") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		head, body, ok := strings.Cut(block, "{")
		if !ok {
			t.Fatalf("site.css: malformed block %q", block)
		}
		r := cssRule{decls: map[string]string{}}
		for _, s := range strings.Split(head, ",") {
			r.selectors = append(r.selectors, strings.TrimSpace(s))
		}
		for _, d := range strings.Split(body, ";") {
			k, v, ok := strings.Cut(d, ":")
			if !ok {
				continue
			}
			r.decls[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
		rules = append(rules, r)
	}
	return src, rules
}

func rootRule(t *testing.T, rules []cssRule) cssRule {
	t.Helper()
	for _, r := range rules {
		if len(r.selectors) == 1 && r.selectors[0] == ":root" {
			return r
		}
	}
	t.Fatal("site.css has no :root rule")
	return cssRule{}
}

var controlSelector = regexp.MustCompile(`(^|[\s>+~])(button|select|input|a\.button)([:\[.\s]|$)`)

func TestStylesheetTokens(t *testing.T) {
	_, rules := readStylesheet(t)
	root := rootRule(t, rules)
	for _, tok := range []string{"--font", "--mono", "--fs", "--fs-small", "--lh", "--s1", "--s2", "--s3", "--s4", "--border", "--radius", "--control-h", "--control-px"} {
		if root.decls[tok] == "" {
			t.Errorf(":root does not define %s", tok)
		}
	}
	if root.decls["--radius"] != "0" {
		t.Errorf("--radius is %q, want 0", root.decls["--radius"])
	}
}

func TestStylesheetSharedControls(t *testing.T) {
	_, rules := readStylesheet(t)
	want := map[string]string{
		"height":        "var(--control-h)",
		"padding":       "0 var(--control-px)",
		"border":        "var(--border)",
		"border-radius": "var(--radius)",
		"font-family":   "var(--font)",
		"font-size":     "var(--fs)",
		"line-height":   "var(--lh)",
	}
	sized := []string{"height", "min-height", "max-height", "padding", "padding-top", "padding-bottom", "padding-left", "padding-right",
		"border", "border-width", "border-style", "border-top", "border-bottom", "border-left", "border-right", "border-radius", "font", "font-size", "font-family", "line-height"}
	shared := 0
	for _, r := range rules {
		covers := map[string]bool{}
		named := false
		for _, s := range r.selectors {
			for _, m := range controlSelector.FindAllStringSubmatch(s, -1) {
				named = true
				if !strings.Contains(s, "[type=checkbox]") || strings.Contains(s, ":not([type=checkbox])") {
					covers[m[2]] = true
				}
			}
		}
		if !named {
			continue
		}
		if covers["button"] && covers["select"] && covers["input"] && covers["a.button"] && r.decls["height"] != "" {
			shared++
			for k, v := range want {
				if r.decls[k] != v {
					t.Errorf("shared control rule sets %s: %q, want %q", k, r.decls[k], v)
				}
			}
			continue
		}
		for _, k := range sized {
			if _, ok := r.decls[k]; ok {
				t.Errorf("rule %v overrides the shared control %s", r.selectors, k)
			}
		}
	}
	if shared != 1 {
		t.Fatalf("site.css has %d shared rules for button, select, input and a.button, want 1", shared)
	}
}

var spacingValue = regexp.MustCompile(`^(0|auto|var\(--s[1-4]\)|var\(--control-px\))( (0|auto|var\(--s[1-4]\)|var\(--control-px\))){0,3}$`)

func TestStylesheetSpacingGrid(t *testing.T) {
	_, rules := readStylesheet(t)
	for _, r := range rules {
		for k, v := range r.decls {
			if strings.HasPrefix(k, "margin") || strings.HasPrefix(k, "padding") || k == "gap" || k == "row-gap" || k == "column-gap" {
				if !spacingValue.MatchString(v) {
					t.Errorf("%v %s: %q is off the spacing scale", r.selectors, k, v)
				}
			}
		}
		sel := strings.Join(r.selectors, ",")
		if sel == "th,td" {
			if r.decls["padding"] != "var(--s1) var(--control-px)" || r.decls["height"] != "var(--control-h)" {
				t.Errorf("table cells: padding %q height %q, want the control inset and height", r.decls["padding"], r.decls["height"])
			}
		}
	}
	for _, cls := range []string{".actions", ".toolbar"} {
		found := false
		for _, r := range rules {
			for _, s := range r.selectors {
				if s == cls && r.decls["gap"] == "var(--s2)" && r.decls["align-items"] == "center" {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("%s is not a centred row with gap var(--s2)", cls)
		}
	}
}

var colourLiteral = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(`)

func TestStylesheetPlain(t *testing.T) {
	src, rules := readStylesheet(t)
	for _, banned := range []string{"gradient", "box-shadow", "text-shadow", "text-transform", "letter-spacing", "transition", "animation"} {
		if strings.Contains(src, banned) {
			t.Errorf("site.css uses %s", banned)
		}
	}
	palette := map[string]bool{"--bg": true, "--subtle": true, "--fg": true, "--muted": true, "--rule": true, "--ok": true, "--warn": true, "--bad": true, "--public": true, "--private": true, "--internal": true, "--protected": true, "--container": true, "--sandbox": true}
	for _, r := range rules {
		isRoot := len(r.selectors) == 1 && (r.selectors[0] == ":root" || r.selectors[0] == darkRoot)
		for k, v := range r.decls {
			if isRoot && colourLiteral.MatchString(v) && !palette[k] {
				t.Errorf(":root colour %s is outside the neutral and status palette", k)
			}
			if !isRoot && colourLiteral.MatchString(v) {
				t.Errorf("%v %s: colour literal %q outside :root", r.selectors, k, v)
			}
			if !isRoot && k == "border-radius" && v != "var(--radius)" {
				t.Errorf("%v border-radius %q", r.selectors, v)
			}
		}
	}
}

var (
	classAttr   = regexp.MustCompile(`class="([^"]*)"`)
	styleInline = regexp.MustCompile(`(?i)\sstyle=|<style`)
)

func TestTemplatesUseGlobalStyles(t *testing.T) {
	src, _ := readStylesheet(t)
	names, err := fs.Glob(dashFiles, "templates/*.html")
	if err != nil || len(names) == 0 {
		t.Fatalf("templates: %v %v", names, err)
	}
	for _, n := range names {
		b, err := fs.ReadFile(dashFiles, n)
		if err != nil {
			t.Fatal(err)
		}
		page := string(b)
		if styleInline.MatchString(page) {
			t.Errorf("%s styles itself instead of using site.css", n)
		}
		for _, r := range page {
			if r >= 0x2190 {
				t.Errorf("%s has a pictograph %q", n, r)
			}
		}
		for _, m := range classAttr.FindAllStringSubmatch(page, -1) {
			if strings.Contains(m[1], "{{") {
				continue
			}
			for _, c := range strings.Fields(m[1]) {
				if !regexp.MustCompile(`\.` + regexp.QuoteMeta(c) + `([^a-zA-Z0-9_-]|$)`).MatchString(src) {
					t.Errorf("%s uses class %q, which site.css does not define", n, c)
				}
			}
		}
	}
}

func TestStylesheetFilterBox(t *testing.T) {
	_, rules := readStylesheet(t)
	decls := func(sel string) map[string]string {
		for _, r := range rules {
			if strings.Join(r.selectors, ",") == sel {
				return r.decls
			}
		}
		t.Fatalf("site.css has no rule for %s", sel)
		return nil
	}
	if d := decls(".filter-box"); d["position"] != "relative" {
		t.Errorf(".filter-box position %q, want relative so the count sits inside it", d["position"])
	}
	if d := decls(".filter-box input"); d["width"] != "100%" {
		t.Errorf(".filter-box input width %q, want 100%%", d["width"])
	}
	if d := decls(".filter-count"); d["position"] != "absolute" || d["right"] == "" || d["top"] == "" || d["bottom"] == "" {
		t.Errorf(".filter-count is not placed inside the filter box at its right end: %v", d)
	}
	if d := decls(".filter-chips"); d["display"] != "flex" || d["flex-wrap"] != "wrap" {
		t.Errorf(".filter-chips is not a wrapping row: %v", d)
	}
}

func TestStylesheetPageWidth(t *testing.T) {
	_, rules := readStylesheet(t)
	root := rootRule(t, rules)
	if root.decls["--page"] != "1600px" {
		t.Errorf("--page is %q, want 1600px", root.decls["--page"])
	}
	found := false
	for _, r := range rules {
		if strings.Join(r.selectors, ",") == "header,main,footer,.install" {
			found = r.decls["width"] == "80%" && r.decls["max-width"] == "var(--page)" && r.decls["margin"] == "0 auto"
		}
	}
	if !found {
		t.Error("header, main, footer and .install are not 80% wide, capped at --page and centred")
	}
	for _, r := range rules {
		if strings.Join(r.selectors, ",") == ".scroll table" && r.decls["min-width"] == "960px" {
			return
		}
	}
	t.Error(".scroll table has no min-width, so a narrow screen squashes the table")
}
