package front

import (
	"net/url"
	"reflect"
	"testing"

	"github.com/orbelle/shipelle/internal/dashpb"
)

func bothTypes() []App {
	box := func(id, app, state string, labels map[string]string) *dashpb.Sandbox {
		return &dashpb.Sandbox{Id: id, App: app, State: state, Image: "acr.io/" + app + ":5", Revision: app + "--d1", Labels: labels}
	}
	old := box("box-0", "mail", "Running", nil)
	old.Superseded = true
	return append(listFixture(), sandboxApps(&dashpb.Sandboxes{List: []*dashpb.Sandbox{
		old,
		box("box-1", "mail", "Running", map[string]string{"shipelle-app": "mail", "group": "acme"}),
		box("box-2", "night", "Stopped", map[string]string{"shipelle-app": "night", "type": "worker"}),
		box("box-3", "", "Running", map[string]string{"group": "acme"}),
	}})...)
}

func TestTheFilterHoldsForBothTypes(t *testing.T) {
	for f, want := range map[string]string{
		"":                             "alpha,broken,gone,mail,night,sick,zeta",
		"active:yes order:name":        "broken,mail,sick,zeta",
		"active:no":                    "alpha,gone,night",
		"type:sandbox":                 "mail,night",
		"type:container":               "alpha,broken,gone,sick,zeta",
		"type:sandbox type:container":  "alpha,broken,gone,mail,night,sick,zeta",
		"type:sandbox active:yes":      "mail",
		"type:worker":                  "night",
		"mail":                         "mail",
		"night--d1":                    "night",
		"acr.io/":                      "alpha,broken,gone,mail,night,sick,zeta",
		"group:acme":                   "mail",
		"health:unknown":               "gone",
		"order:health type:sandbox":    "mail,night",
		"order:health":                 "broken,sick,gone,alpha,zeta,mail,night",
		"order:access":                 "gone,sick,alpha,broken,zeta,mail,night",
		"order:replicas active:yes":    "zeta,broken,sick,mail",
		"type:container health:failed": "broken",
	} {
		l := buildAppList(bothTypes(), url.Values{"f": {f}})
		if got := names(l); got != want || l.Total != 7 {
			t.Errorf("%q: %s of %d, want %s of 7", f, got, l.Total, want)
		}
	}
	l := buildAppList(bothTypes(), url.Values{"f": {"mail"}})
	want := []tagChip{
		{Text: "active:yes", Href: "/?f=mail+active%3Ayes"},
		{Text: "type:sandbox", Class: "tag-type-sandbox", Href: "/?f=mail+type%3Asandbox"},
		{Text: "group:acme", Href: "/?f=mail+group%3Aacme"},
	}
	if !reflect.DeepEqual(l.Rows[0].Tags, want) {
		t.Errorf("the tags of a sandbox: %+v", l.Rows[0].Tags)
	}
}
