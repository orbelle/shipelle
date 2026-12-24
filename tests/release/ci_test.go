package release

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestCIRunsOnPushesToMainAndFresh(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^on:\n(?:  .*\n)*?  push:\n    branches: \[(.*)\]$`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("ci.yml names no branches under on.push")
	}
	branches := strings.Split(m[1], ", ")
	for _, want := range []string{"main", "fresh"} {
		if !slices.Contains(branches, want) {
			t.Errorf("ci.yml does not run on a push to %s: %v", want, branches)
		}
	}
}
