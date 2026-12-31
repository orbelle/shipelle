package front

import (
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const darkRoot = `:root[data-theme="dark"]`

var palette = []string{"--bg", "--subtle", "--fg", "--muted", "--rule", "--ok", "--warn", "--bad", "--public", "--private", "--internal", "--protected", "--container", "--sandbox"}

func themeRules(t *testing.T) (light, dark cssRule) {
	t.Helper()
	_, rules := readStylesheet(t)
	light = rootRule(t, rules)
	for _, r := range rules {
		if len(r.selectors) == 1 && r.selectors[0] == darkRoot {
			return light, r
		}
	}
	t.Fatalf("site.css has no %s rule", darkRoot)
	return
}

func TestStylesheetDarkPalette(t *testing.T) {
	light, dark := themeRules(t)
	if light.decls["color-scheme"] != "light" || dark.decls["color-scheme"] != "dark" {
		t.Errorf("color-scheme light %q dark %q", light.decls["color-scheme"], dark.decls["color-scheme"])
	}
	want := map[string]bool{"color-scheme": true}
	for _, k := range palette {
		want[k] = true
		if !colourLiteral.MatchString(light.decls[k]) {
			t.Errorf(":root %s is %q, want a colour", k, light.decls[k])
		}
		if !colourLiteral.MatchString(dark.decls[k]) {
			t.Errorf("dark %s is %q, want a colour", k, dark.decls[k])
		}
	}
	for k := range dark.decls {
		if !want[k] {
			t.Errorf("dark rule sets %s, outside the palette", k)
		}
	}
}

var hexColour = regexp.MustCompile(`^#([0-9a-fA-F]{6})$`)

func luminance(t *testing.T, v string) float64 {
	t.Helper()
	m := hexColour.FindStringSubmatch(v)
	if m == nil {
		t.Fatalf("colour %q is not #rrggbb", v)
	}
	var c [3]float64
	for i := range c {
		n, _ := strconv.ParseUint(m[1][2*i:2*i+2], 16, 8)
		s := float64(n) / 255
		if s <= 0.03928 {
			c[i] = s / 12.92
		} else {
			c[i] = math.Pow((s+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2]
}

func contrast(t *testing.T, a, b string) float64 {
	x, y := luminance(t, a), luminance(t, b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

func TestStylesheetContrast(t *testing.T) {
	light, dark := themeRules(t)
	pairs := [][2]string{{"--fg", "--bg"}, {"--fg", "--subtle"}, {"--muted", "--bg"}, {"--muted", "--subtle"}, {"--bad", "--subtle"}}
	for _, k := range []string{"--ok", "--warn", "--bad", "--public", "--private", "--internal", "--protected", "--container", "--sandbox"} {
		pairs = append(pairs, [2]string{k, "--bg"})
	}
	for name, r := range map[string]cssRule{"light": light, "dark": dark} {
		for _, p := range pairs {
			if c := contrast(t, r.decls[p[0]], r.decls[p[1]]); c < 4.5 {
				t.Errorf("%s: %s on %s is %.2f:1, under WCAG AA 4.5:1", name, p[0], p[1], c)
			}
		}
	}
}

func colourDistance(t *testing.T, a, b string) float64 {
	t.Helper()
	x, y := hexColour.FindStringSubmatch(a), hexColour.FindStringSubmatch(b)
	if x == nil || y == nil {
		t.Fatalf("colours %q and %q are not both #rrggbb", a, b)
	}
	sum := 0.0
	for i := 0; i < 6; i += 2 {
		m, _ := strconv.ParseInt(x[1][i:i+2], 16, 32)
		n, _ := strconv.ParseInt(y[1][i:i+2], 16, 32)
		sum += float64((m - n) * (m - n))
	}
	return math.Sqrt(sum)
}

func TestTypeColoursDiffer(t *testing.T) {
	light, dark := themeRules(t)
	for name, r := range map[string]cssRule{"light": light, "dark": dark} {
		if d := colourDistance(t, r.decls["--container"], r.decls["--sandbox"]); d < 140 {
			t.Errorf("%s: --container and --sandbox are only %.0f apart", name, d)
		}
		for _, own := range []string{"--container", "--sandbox"} {
			for _, k := range []string{"--fg", "--muted", "--ok", "--warn", "--bad", "--public", "--private", "--internal", "--protected"} {
				if d := colourDistance(t, r.decls[own], r.decls[k]); d < 70 {
					t.Errorf("%s: %s and %s are only %.0f apart", name, own, k, d)
				}
			}
		}
	}
}

var (
	scriptTag   = regexp.MustCompile(`<script[^>]*>`)
	themeSelect = `<select aria-label="Theme" data-testid="theme-select"><option value="system">System</option><option value="light">Light</option><option value="dark">Dark</option></select>`
)

func TestLayoutThemeControl(t *testing.T) {
	f := &Front{}
	for _, c := range []struct {
		name string
		p    page
	}{
		{"signin.html", page{Title: "Sign in", Data: "example.com"}},
		{"signed_out.html", page{Title: "Signed out"}},
		{"signed_out.html", page{Title: "Signed out", Me: "dev@example.com", CSRF: "x"}},
	} {
		rec := httptest.NewRecorder()
		f.render(rec, http.StatusOK, c.name, c.p)
		body := rec.Body.String()
		head, rest, _ := strings.Cut(body, "</head>")
		scripts := scriptTag.FindAllString(head, -1)
		if len(scripts) == 0 || scripts[0] != `<script src="/static/theme.js">` {
			t.Errorf("%s: head scripts %v, want /static/theme.js first, synchronous", c.name, scripts)
		}
		for _, s := range scriptTag.FindAllString(body, -1) {
			if !strings.Contains(s, ` src="/static/`) {
				t.Errorf("%s: inline script %s", c.name, s)
			}
		}
		if ti, ci := strings.Index(head, "/static/theme.js"), strings.Index(head, "/static/site.css"); ti < 0 || ci < 0 || ti > ci {
			t.Errorf("%s: theme.js does not come before site.css", c.name)
		}
		header, _, _ := strings.Cut(rest, "</header>")
		i := strings.Index(header, themeSelect)
		if i < 0 {
			t.Fatalf("%s: the header has no theme select: %s", c.name, header)
		}
		if c.p.Me != "" {
			if s := strings.Index(header, `data-testid="settings-link"`); s < i {
				t.Errorf("%s: the theme select is not before the other menu items", c.name)
			}
		}
	}
}

func TestThemeScriptServed(t *testing.T) {
	mux := http.NewServeMux()
	(&Front{}).Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/static/theme.js", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("theme.js: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, s := range []string{`"shipelle-theme"`, `"(prefers-color-scheme: dark)"`, `"data-theme"`, `"storage"`, `select[data-testid=theme-select]`} {
		if !strings.Contains(body, s) {
			t.Errorf("theme.js lacks %s", s)
		}
	}
}
