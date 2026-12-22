package front

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestListURL(t *testing.T) {
	const custom, azure = "https://web.shipelle.example.org", "https://web.example-1.westeurope.azurecontainerapps.io"
	for _, c := range []struct {
		urls []string
		want string
	}{
		{[]string{custom, azure}, custom},
		{[]string{azure, custom}, custom},
		{[]string{azure}, ""},
		{[]string{"https://AZURECONTAINERAPPS.IO"}, ""},
		{nil, ""},
		{[]string{"http://web.shipelle.example.org", azure}, ""},
		{[]string{"https://web.azurecontainerapps.io.example.com"}, "https://web.azurecontainerapps.io.example.com"},
	} {
		if got := (appRow{App: App{URLs: c.urls}}).ListURL(); got != c.want {
			t.Errorf("ListURL(%v) = %q, want %q", c.urls, got, c.want)
		}
	}
}

func cells(row string) []string {
	var out []string
	for _, part := range strings.Split(row, "<td")[1:] {
		out = append(out, strings.SplitN(part, "</td>", 2)[0])
	}
	return out
}

func TestRowsTemplate(t *testing.T) {
	list := buildAppList([]App{
		{Name: "web", Access: "public", Status: "Running", Health: "Healthy", Replicas: 2, Revision: "web--r7", Image: "acr.io/web:1.2", URLs: []string{"https://web.shipelle.example.org", "https://web.example-1.westeurope.azurecontainerapps.io"}},
		{Name: "jobs", Access: "internal", Status: "Running", Health: "Healthy", Replicas: 1, Revision: "jobs--r1", Image: "acr.io/jobs:3"},
		{Name: "raw", Access: "public", Status: "Running", Health: "Healthy", Replicas: 0, Revision: "raw--r2", Image: "acr.io/raw:9", URLs: []string{"https://raw.example-1.westeurope.azurecontainerapps.io"}},
	}, url.Values{"f": {"order:name"}})
	var b strings.Builder
	if err := parsePages("apps.html")["apps.html"].ExecuteTemplate(&b, "rows", list); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, bad := range []string{"revision", "azurecontainerapps.io", "--r", ">internal<", "none", "muted"} {
		if strings.Contains(out, bad) {
			t.Errorf("the rows show %q:\n%s", bad, out)
		}
	}
	rows := strings.Split(out, "</tr>")
	want := map[string]string{
		"jobs": `url:<br>replicas: 1<br>image: acr.io/jobs:3`,
		"raw":  `url:<br>replicas: 0<br>image: acr.io/raw:9`,
		"web":  `url: <a href="https://web.shipelle.example.org" rel="noopener noreferrer" data-testid="list-url">https://web.shipelle.example.org</a><br>replicas: 2<br>image: acr.io/web:1.2`,
	}
	seen := 0
	for _, r := range rows {
		c := cells(r)
		if len(c) == 0 {
			continue
		}
		seen++
		if len(c) != 2 {
			t.Fatalf("a row has %d cells, want 2:\n%s", len(c), r)
		}
		name := strings.SplitN(strings.SplitN(c[0], "\">", 3)[1], "<", 2)[0]
		got := strings.TrimPrefix(c[1], ` class="detail" data-testid="detail">`)
		if got != want[name] {
			t.Errorf("%s detail cell:\n got %s\nwant %s", name, got, want[name])
		}
	}
	if seen != 3 {
		t.Fatalf("%d rows rendered, want 3:\n%s", seen, out)
	}
	b.Reset()
	if err := parsePages("apps.html")["apps.html"].ExecuteTemplate(&b, "rows", appList{Total: 3}); err != nil || !strings.Contains(b.String(), `<td colspan="2" class="muted">No apps match this filter.</td>`) {
		t.Fatalf("the empty list: %v %s", err, b.String())
	}
}

func TestAppStateTemplate(t *testing.T) {
	page := appPage{CSRF: "tok", App: Status{
		Name: "web", Access: "public", Image: "acr.io/web:1.2",
		URLs: []string{"https://web.shipelle.example.org", "https://web.example-1.westeurope.azurecontainerapps.io"},
		Revisions: []Revision{
			{Name: "web--r7", Active: true, Traffic: 100, Health: "Healthy", State: "Running", Replicas: 1, Created: time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC)},
			{Name: "web--r6", Active: false, Traffic: 0, Health: "Healthy", State: "Stopped", Created: time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)},
		},
	}}
	var b strings.Builder
	if err := parsePages("app.html")["app.html"].ExecuteTemplate(&b, "state", page); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, u := range page.App.URLs {
		if !strings.Contains(out, `<a href="`+u+`" rel="noopener noreferrer">`+u+`</a>`) {
			t.Errorf("the app page does not link %s", u)
		}
	}
	for name, active := range map[string]string{"web--r7": "active", "web--r6": "inactive"} {
		i := strings.Index(out, `<td class="mono">`+name+`</td>`)
		if i < 0 {
			t.Fatalf("the app page has no revision %s", name)
		}
		row := strings.SplitN(out[i:], "</tr>", 2)[0]
		if c := cells(row); len(c) < 3 || c[2] != ">"+active {
			t.Errorf("revision %s: %v, want %s", name, c, active)
		}
	}
}
