package front

import (
	"testing"

	"github.com/orbelle/shipelle/internal/dashpb"
)

func TestToAccessViewRows(t *testing.T) {
	cases := []struct {
		def       string
		marked    []string
		name      string
		wantMark  bool
		wantOp    bool
		wantLabel string
	}{
		{"", nil, "a", false, false, "Inherited (all)"},
		{"all", []string{"a"}, "a", true, true, "Inherited (all)"},
		{"operator", nil, "a", false, true, "Inherited (operator only)"},
		{"operator", []string{"a"}, "a", true, true, "Inherited (operator only)"},
	}
	for _, c := range cases {
		v := toAccessView("tok", "/x", &dashpb.SecretAccess{Scope: "web", AccessDefault: c.def, OperatorOnly: c.marked, Names: []string{c.name}})
		if len(v.Rows) != 1 {
			t.Fatalf("%+v: rows %+v", c, v.Rows)
		}
		r := v.Rows[0]
		if r.Marked != c.wantMark || r.OperatorOnly != c.wantOp || r.Inherited != c.wantLabel {
			t.Errorf("default %q marked %v: got %+v", c.def, c.marked, r)
		}
	}
}
