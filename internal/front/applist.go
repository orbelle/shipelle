package front

import (
	"net/url"
	"sort"
	"strings"

	"github.com/orbelle/shipelle/internal/appconfig"
)

const (
	defaultFilter  = "active:yes order:name"
	maxFilterBytes = 256
)

var tagKeys = map[string]bool{"active": true, "access": true, "health": true, "protected": true}

var orders = map[string]bool{"name": true, "access": true, "health": true, "replicas": true}

var typeTags = map[string]bool{appconfig.TypeContainer: true, appconfig.TypeSandbox: true}

type tagChip struct {
	Text  string
	Class string
	Href  string
}

type appRow struct {
	App
	Active    bool
	HealthTag string
	AccessTag string
	Tags      []tagChip
}

type appList struct {
	Filter string
	Chips  []tagChip
	Rows   []appRow
	Total  int

	Sandboxes *sandboxList
}

type listFilter struct {
	tokens []string
	tags   map[string]map[string]bool
	own    map[string]map[string]bool
	text   []string
	order  string
}

func activeOf(a App) bool {
	if a.Sandbox {
		return strings.EqualFold(a.Status, "Running")
	}
	return a.Replicas > 0 && !strings.EqualFold(a.Status, "Stopped") && !strings.EqualFold(a.Status, "Suspended")
}

func healthOf(a App) string {
	if strings.EqualFold(a.Provisioning, "Failed") || strings.EqualFold(a.RevisionState, "Failed") {
		return "failed"
	}
	switch h := strings.ToLower(a.Health); h {
	case "healthy", "unhealthy":
		return h
	}
	return "unknown"
}

func accessOf(a App) string {
	switch v := strings.ToLower(a.Access); v {
	case "public", "private", "internal":
		return v
	}
	return "unknown"
}

func tagClass(tag string) string {
	switch tag {
	case "type:" + appconfig.TypeContainer, "type:" + appconfig.TypeSandbox, "access:public", "access:private", "access:internal", "health:healthy", "health:unhealthy", "health:failed":
		return "tag-" + strings.Replace(tag, ":", "-", 1)
	case "protected:yes":
		return "tag-protected"
	}
	return ""
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func rowOf(a App) appRow {
	r := appRow{App: a, Active: activeOf(a)}
	if !a.Sandbox {
		r.HealthTag = healthOf(a)
	}
	if !a.Sandbox && !a.Outside {
		r.AccessTag = accessOf(a)
	}
	return r
}

func (r appRow) shipelleTags() []string {
	if r.Sandbox {
		return []string{"active:" + yesNo(r.Active), "type:" + appconfig.TypeSandbox}
	}
	out := []string{"active:" + yesNo(r.Active), "type:" + appconfig.TypeContainer}
	if r.AccessTag != "" {
		out = append(out, "access:"+r.AccessTag)
	}
	out = append(out, "health:"+r.HealthTag)
	if r.Protected {
		out = append(out, "protected:yes")
	}
	return out
}

func (r appRow) tags() []string {
	out := r.shipelleTags()
	keys := make([]string, 0, len(r.App.Tags))
	for k := range r.App.Tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+":"+r.App.Tags[k])
	}
	return out
}

func (r appRow) ListURL() string {
	for _, u := range r.URLs {
		p, err := url.Parse(u)
		if err != nil || p.Scheme != "https" || p.Host == "" {
			continue
		}
		if h := strings.ToLower(p.Hostname()); h == "azurecontainerapps.io" || strings.HasSuffix(h, ".azurecontainerapps.io") {
			continue
		}
		return u
	}
	return ""
}

func ownTagKeys(list []App) map[string]bool {
	keys := map[string]bool{}
	for _, a := range list {
		for k := range a.Tags {
			if !tagKeys[k] && k != "order" {
				keys[k] = true
			}
		}
	}
	return keys
}

func parseFilter(raw string, ownKeys map[string]bool) listFilter {
	if len(raw) > maxFilterBytes {
		raw = raw[:maxFilterBytes]
	}
	f := listFilter{tags: map[string]map[string]bool{}, own: map[string]map[string]bool{}, order: "name"}
	seen := map[string]bool{}
	for _, tok := range strings.Fields(strings.ToLower(raw)) {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		f.tokens = append(f.tokens, tok)
		k, v, ok := strings.Cut(tok, ":")
		switch {
		case ok && k == "order" && orders[v]:
			f.order = v
		case ok && (tagKeys[k] && v != "" || k == "type" && typeTags[v]):
			if f.tags[k] == nil {
				f.tags[k] = map[string]bool{}
			}
			f.tags[k][v] = true
		case ok && ownKeys[k] && v != "":
			if f.own[k] == nil {
				f.own[k] = map[string]bool{}
			}
			f.own[k][v] = true
		default:
			f.text = append(f.text, tok)
		}
	}
	return f
}

func (f listFilter) String() string { return strings.Join(f.tokens, " ") }

func (f listFilter) matches(r appRow) bool {
	have := map[string]string{}
	for _, t := range r.shipelleTags() {
		k, v, _ := strings.Cut(t, ":")
		have[k] = v
	}
	for k, want := range f.tags {
		if !want[have[k]] {
			return false
		}
	}
	for k, want := range f.own {
		if !want[r.App.Tags[k]] {
			return false
		}
	}
	hay := strings.ToLower(r.Name + " " + r.Revision + " " + r.Image)
	for _, t := range f.text {
		if !strings.Contains(hay, t) {
			return false
		}
	}
	return true
}

func filterHref(tokens []string) string {
	return "/?f=" + url.QueryEscape(strings.Join(tokens, " "))
}

func (f listFilter) with(tag string) string {
	for _, t := range f.tokens {
		if t == tag {
			return filterHref(f.tokens)
		}
	}
	return filterHref(append(append([]string{}, f.tokens...), tag))
}

func (f listFilter) without(tag string) string {
	var rest []string
	for _, t := range f.tokens {
		if t != tag {
			rest = append(rest, t)
		}
	}
	return filterHref(rest)
}

var healthRank = map[string]int{"failed": 0, "unhealthy": 1, "unknown": 2, "healthy": 3, "": 4}

func sortRows(rows []appRow, order string) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch order {
		case "access":
			if a.AccessTag != b.AccessTag {
				return b.AccessTag == "" || a.AccessTag != "" && a.AccessTag < b.AccessTag
			}
		case "health":
			if healthRank[a.HealthTag] != healthRank[b.HealthTag] {
				return healthRank[a.HealthTag] < healthRank[b.HealthTag]
			}
		case "replicas":
			if a.Replicas != b.Replicas {
				return a.Replicas > b.Replicas
			}
		}
		return a.Name < b.Name
	})
}

func buildAppList(list []App, q url.Values) appList {
	raw := defaultFilter
	if q.Has("f") {
		raw = q.Get("f")
	}
	f := parseFilter(raw, ownTagKeys(list))
	out := appList{Filter: f.String(), Total: len(list), Rows: []appRow{}}
	for _, tok := range f.tokens {
		out.Chips = append(out.Chips, tagChip{Text: tok, Class: tagClass(tok), Href: f.without(tok)})
	}
	for _, a := range list {
		r := rowOf(a)
		if !f.matches(r) {
			continue
		}
		for _, t := range r.tags() {
			r.Tags = append(r.Tags, tagChip{Text: t, Class: tagClass(t), Href: f.with(t)})
		}
		out.Rows = append(out.Rows, r)
	}
	sortRows(out.Rows, f.order)
	return out
}
