package front

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestActiveOf(t *testing.T) {
	for status, want := range map[string]bool{"Running": true, "": true, "running": true, "Stopped": false, "stopped": false, "Suspended": false} {
		if got := activeOf(App{Status: status, Replicas: 1}); got != want {
			t.Errorf("runningStatus %q with 1 replica: active %v, want %v", status, got, want)
		}
		if activeOf(App{Status: status, Replicas: 0}) {
			t.Errorf("runningStatus %q with 0 replicas is active", status)
		}
	}
}

func TestHealthOf(t *testing.T) {
	for _, c := range []struct {
		app  App
		want string
	}{
		{App{Health: "Healthy"}, "healthy"},
		{App{Health: "Unhealthy"}, "unhealthy"},
		{App{Health: "unknown"}, "unknown"},
		{App{Health: "None"}, "unknown"},
		{App{Health: "Healthy", Provisioning: "Failed"}, "failed"},
		{App{Health: "Unhealthy", RevisionState: "Failed"}, "failed"},
	} {
		if got := healthOf(c.app); got != c.want {
			t.Errorf("%+v: health %q, want %q", c.app, got, c.want)
		}
	}
}

func TestParseFilter(t *testing.T) {
	f := parseFilter("  Active:yes order:replicas web  access:public access:private web foo:bar order:nope ", nil)
	if f.order != "replicas" {
		t.Errorf("order %q", f.order)
	}
	if !f.tags["active"]["yes"] || !f.tags["access"]["public"] || !f.tags["access"]["private"] {
		t.Errorf("tags %v", f.tags)
	}
	if !reflect.DeepEqual(f.text, []string{"web", "foo:bar", "order:nope"}) {
		t.Errorf("text %v", f.text)
	}
	if f.String() != "active:yes order:replicas web access:public access:private foo:bar order:nope" {
		t.Errorf("canonical %q", f.String())
	}
	if g := parseFilter("", nil); g.order != "name" || len(g.tags) != 0 || len(g.text) != 0 {
		t.Errorf("empty filter: %+v", g)
	}
	if g := parseFilter(strings.Repeat("a", 1000), nil); len(g.String()) != maxFilterBytes {
		t.Errorf("filter not capped: %d", len(g.String()))
	}
}

func listFixture() []App {
	return []App{
		{Name: "zeta", Access: "public", Status: "Running", Health: "Healthy", Replicas: 2, Revision: "zeta--r1", Image: "acr.io/zeta:1"},
		{Name: "alpha", Access: "private", Status: "Running", Health: "Healthy", Replicas: 0, Revision: "alpha--r3", Image: "acr.io/alpha:7"},
		{Name: "gone", Access: "internal", Status: "Stopped", Health: "unknown", Revision: "gone--r1", Image: "acr.io/gone:1"},
		{Name: "sick", Access: "internal", Status: "Running", Health: "Unhealthy", Replicas: 1, Revision: "sick--r1", Image: "acr.io/sick:1"},
		{Name: "broken", Access: "public", Status: "Running", Health: "Healthy", Provisioning: "Failed", Replicas: 1, Revision: "broken--r2", Image: "acr.io/broken:2", Protected: true, ProtectedBy: "tag Protected=true"},
	}
}

func names(l appList) string {
	var n []string
	for _, r := range l.Rows {
		n = append(n, r.Name)
	}
	return strings.Join(n, ",")
}

func TestBuildAppList(t *testing.T) {
	for _, c := range []struct {
		q    url.Values
		want string
	}{
		{url.Values{}, "broken,sick,zeta"},
		{url.Values{"f": {""}}, "alpha,broken,gone,sick,zeta"},
		{url.Values{"f": {"active:no"}}, "alpha,gone"},
		{url.Values{"f": {"access:internal"}}, "gone,sick"},
		{url.Values{"f": {"access:public access:private"}}, "alpha,broken,zeta"},
		{url.Values{"f": {"health:failed"}}, "broken"},
		{url.Values{"f": {"health:unhealthy"}}, "sick"},
		{url.Values{"f": {"protected:yes"}}, "broken"},
		{url.Values{"f": {"ALP"}}, "alpha"},
		{url.Values{"f": {"alpha--r3"}}, "alpha"},
		{url.Values{"f": {"acr.io/zeta"}}, "zeta"},
		{url.Values{"f": {"nothing-matches"}}, ""},
		{url.Values{"f": {"order:replicas"}}, "zeta,broken,sick,alpha,gone"},
		{url.Values{"f": {"order:health"}}, "broken,sick,gone,alpha,zeta"},
		{url.Values{"f": {"order:access"}}, "gone,sick,alpha,broken,zeta"},
	} {
		if got := names(buildAppList(listFixture(), c.q)); got != c.want {
			t.Errorf("%v: %s, want %s", c.q, got, c.want)
		}
	}
	l := buildAppList(listFixture(), url.Values{})
	if l.Filter != defaultFilter || l.Total != 5 {
		t.Fatalf("default filter %q, total %d", l.Filter, l.Total)
	}
	if len(l.Chips) != 2 || l.Chips[0].Text != "active:yes" || l.Chips[0].Href != "/?f=order%3Aname" || l.Chips[1].Href != "/?f=active%3Ayes" {
		t.Fatalf("bar chips %+v", l.Chips)
	}
	var broken appRow
	for _, r := range l.Rows {
		if r.Name == "broken" {
			broken = r
		}
	}
	want := []tagChip{
		{Text: "active:yes", Href: "/?f=active%3Ayes+order%3Aname"},
		{Text: "type:container", Class: "tag-type-container", Href: "/?f=active%3Ayes+order%3Aname+type%3Acontainer"},
		{Text: "access:public", Class: "tag-access-public", Href: "/?f=active%3Ayes+order%3Aname+access%3Apublic"},
		{Text: "health:failed", Class: "tag-health-failed", Href: "/?f=active%3Ayes+order%3Aname+health%3Afailed"},
		{Text: "protected:yes", Class: "tag-protected", Href: "/?f=active%3Ayes+order%3Aname+protected%3Ayes"},
	}
	if !reflect.DeepEqual(broken.Tags, want) {
		t.Fatalf("row chips %+v\nwant %+v", broken.Tags, want)
	}
}

func TestTagClasses(t *testing.T) {
	for tag, class := range map[string]string{
		"type:container": "tag-type-container", "type:sandbox": "tag-type-sandbox", "type:worker": "",
		"access:public": "tag-access-public", "access:private": "tag-access-private", "access:internal": "tag-access-internal",
		"protected:yes": "tag-protected", "health:healthy": "tag-health-healthy", "health:unhealthy": "tag-health-unhealthy",
		"health:failed": "tag-health-failed", "health:unknown": "", "active:yes": "", "access:unknown": "",
	} {
		if got := tagClass(tag); got != class {
			t.Errorf("%s: class %q, want %q", tag, got, class)
		}
	}
}

func TestStylesheetTagColours(t *testing.T) {
	_, rules := readStylesheet(t)
	root := rootRule(t, rules)
	want := map[string]string{
		".tag-type-container": "--container", ".tag-type-sandbox": "--sandbox",
		".tag-access-public": "--public", ".tag-access-private": "--private", ".tag-access-internal": "--internal",
		".tag-protected": "--protected", ".tag-health-healthy": "--ok", ".tag-health-unhealthy": "--warn", ".tag-health-failed": "--bad",
	}
	seen := map[string]string{}
	for class, token := range want {
		v := root.decls[token]
		if v == "" {
			t.Errorf(":root has no %s", token)
		}
		if other, dup := seen[v]; dup {
			t.Errorf("%s and %s share the colour %s", class, other, v)
		}
		seen[v] = class
		found := false
		for _, r := range rules {
			if len(r.selectors) == 1 && r.selectors[0] == class && r.decls["color"] == "var("+token+")" {
				found = true
			}
		}
		if !found {
			t.Errorf("site.css has no %s rule coloured var(%s)", class, token)
		}
	}
}

func TestStylesheetTagsHaveNoBox(t *testing.T) {
	_, rules := readStylesheet(t)
	decls := map[string]map[string]string{}
	for _, r := range rules {
		for _, s := range r.selectors {
			if decls[s] == nil {
				decls[s] = map[string]string{}
			}
			for k, v := range r.decls {
				decls[s][k] = v
			}
			if s == ".tag" || strings.HasPrefix(s, ".tag-") || strings.HasPrefix(s, "a.tag") || s == "td > .tag" {
				for k := range r.decls {
					if strings.HasPrefix(k, "border") || strings.HasPrefix(k, "padding") || strings.HasPrefix(k, "background") {
						t.Errorf("%s sets %s: a tag is only its key and value", s, k)
					}
				}
			}
		}
	}
	for _, want := range [][3]string{
		{".tag", "text-decoration", "none"},
		{".tags", "flex-wrap", "wrap"},
		{".tags", "gap", "var(--s1) var(--s3)"},
		{"td > .tag", "margin-right", "var(--s2)"},
		{"a.tag:hover", "text-decoration", "underline"},
		{"a.tag:focus-visible", "text-decoration", "underline"},
		{":focus-visible", "outline", "1px solid var(--fg)"},
		{"a:where(:not(.tag)):hover", "color", "var(--muted)"},
		{".filter-chips .tag", "border", "1px solid"},
	} {
		if got := decls[want[0]][want[1]]; got != want[2] {
			t.Errorf("%s %s is %q, want %q", want[0], want[1], got, want[2])
		}
	}
	if decls["a:hover"] != nil {
		t.Error("a:hover takes the colour of a tag away")
	}
}

func TestTypeFilterChipHasTheColourOfItsType(t *testing.T) {
	l := buildAppList(listFixture(), url.Values{"f": {"type:container type:sandbox"}})
	if len(l.Chips) != 2 || l.Chips[0].Class != "tag-type-container" || l.Chips[1].Class != "tag-type-sandbox" {
		t.Errorf("chips %+v", l.Chips)
	}
}

func ownTagsFixture() []App {
	return []App{
		{Name: "web", Access: "public", Status: "Running", Health: "Healthy", Replicas: 1, Revision: "web--r1", Image: "acr.io/web:1", Tags: map[string]string{"group": "acme", "team": "platform"}},
		{Name: "api", Access: "internal", Status: "Running", Health: "Healthy", Replicas: 1, Revision: "api--r1", Image: "acr.io/api:1", Tags: map[string]string{"group": "acme"}},
		{Name: "notes", Access: "private", Status: "Running", Health: "Healthy", Replicas: 1, Revision: "notes--r1", Image: "acr.io/notes:3", Tags: map[string]string{"group": "notes"}},
		{Name: "plain", Access: "public", Status: "Running", Health: "Healthy", Replicas: 1, Revision: "plain--r1", Image: "acr.io/plain:1"},
	}
}

func TestParseFilterOwnTags(t *testing.T) {
	f := parseFilter("group:acme group:notes team:platform notes:3 order:name", map[string]bool{"group": true, "team": true})
	if !f.own["group"]["acme"] || !f.own["group"]["notes"] || !f.own["team"]["platform"] || len(f.own) != 2 {
		t.Errorf("own tags %v", f.own)
	}
	if !reflect.DeepEqual(f.text, []string{"notes:3"}) || len(f.tags) != 0 {
		t.Errorf("text %v tags %v", f.text, f.tags)
	}
}

func TestBuildAppListOwnTags(t *testing.T) {
	for _, c := range []struct {
		f, want string
	}{
		{"group:acme", "api,web"},
		{"group:notes", "notes"},
		{"group:acme group:notes", "api,notes,web"},
		{"group:acme team:platform", "web"},
		{"group:acme access:internal", "api"},
		{"group:nothing", ""},
		{"plain:1", "plain"},
		{"", "api,notes,plain,web"},
	} {
		if got := names(buildAppList(ownTagsFixture(), url.Values{"f": {c.f}})); got != c.want {
			t.Errorf("%q: %s, want %s", c.f, got, c.want)
		}
	}
	l := buildAppList(ownTagsFixture(), url.Values{"f": {"group:acme"}})
	var web appRow
	for _, r := range l.Rows {
		if r.Name == "web" {
			web = r
		}
	}
	want := []tagChip{
		{Text: "active:yes", Href: "/?f=group%3Aacme+active%3Ayes"},
		{Text: "type:container", Class: "tag-type-container", Href: "/?f=group%3Aacme+type%3Acontainer"},
		{Text: "access:public", Class: "tag-access-public", Href: "/?f=group%3Aacme+access%3Apublic"},
		{Text: "health:healthy", Class: "tag-health-healthy", Href: "/?f=group%3Aacme+health%3Ahealthy"},
		{Text: "group:acme", Href: "/?f=group%3Aacme"},
		{Text: "team:platform", Href: "/?f=group%3Aacme+team%3Aplatform"},
	}
	if !reflect.DeepEqual(web.Tags, want) {
		t.Fatalf("row chips %+v\nwant %+v", web.Tags, want)
	}
	if len(l.Chips) != 1 || l.Chips[0].Text != "group:acme" || l.Chips[0].Href != "/?f=" {
		t.Fatalf("bar chips %+v", l.Chips)
	}
}
