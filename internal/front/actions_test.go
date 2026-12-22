package front

import (
	"strings"
	"testing"
)

func TestStateOffersWhicheverPowerActionApplies(t *testing.T) {
	for _, c := range []struct {
		running     string
		stop, start bool
	}{
		{"Running", true, false},
		{"Stopped", false, true},
		{"", true, true},
		{"Processing", true, true},
	} {
		var b strings.Builder
		data := appPage{CSRF: "tok", App: Status{Name: "web", Running: c.running}}
		if err := pages["app.html"].ExecuteTemplate(&b, "state", data); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		if got := strings.Contains(out, `action="/apps/web/stop"`); got != c.stop {
			t.Errorf("%q: stop offered %v, want %v", c.running, got, c.stop)
		}
		if got := strings.Contains(out, `action="/apps/web/start"`); got != c.start {
			t.Errorf("%q: start offered %v, want %v", c.running, got, c.start)
		}
	}
}

func TestDeleteFormNeedsTheNameTyped(t *testing.T) {
	var b strings.Builder
	data := appPage{CSRF: "tok", App: Status{Name: "web"}, Secrets: []string{"a", "b"}}
	if err := pages["app.html"].ExecuteTemplate(&b, "content", page{Data: data}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, s := range []string{
		`<form method="post" action="/apps/web/destroy"`,
		`<input type="hidden" name="csrf" value="tok">`,
		`<input type="text" name="confirm" autocomplete="off" spellcheck="false" required data-testid="destroy-confirm">`,
		"Type <strong>web</strong> to confirm",
		"its own secrets (2)",
		"<code>apps/web</code>",
		"its volumes with their data",
		"Global secrets, databases and storage buckets stay",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("the delete form lacks %s", s)
		}
	}
	form := out[strings.Index(out, `action="/apps/web/destroy"`):]
	form = form[:strings.Index(form, "</form>")]
	if strings.Contains(form, `value="web"`) {
		t.Error("the delete form fills the name in")
	}
}
