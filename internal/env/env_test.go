package env

import "testing"

func TestPathStaysInScope(t *testing.T) {
	s := Scope{Name: "dev", Subscription: "00000000-0000-0000-0000-0000000000a1", ResourceGroup: "dev-test-rg"}
	id := "/subscriptions/00000000-0000-0000-0000-0000000000a1/resourceGroups/dev-test-rg"
	for _, rel := range []string{"", "/providers/Microsoft.App/containerApps", "/providers/Microsoft.App/containerApps/web"} {
		p, err := s.Path(rel)
		if err != nil || p != id+rel {
			t.Fatalf("%q: %q, %v", rel, p, err)
		}
	}
	for _, rel := range []string{"x", "/..", "/../other-rg", "/a/./b", "/a?api-version=1", "/a#b", "/%2e%2e", "\\..", "/a\\..\\b"} {
		if p, err := s.Path(rel); err == nil {
			t.Fatalf("%q: accepted as %q", rel, p)
		}
	}
}
