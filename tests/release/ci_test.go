package release

import (
	"os"
	"regexp"
	"testing"
)

func TestCIRunsOnPushesToMainAlone(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^on:\n(?:  .*\n)*?  push:\n    branches: \[(.*)\]$`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("ci.yml names no branches under on.push")
	}
	if m[1] != "main" {
		t.Errorf("ci.yml runs on pushes to [%s], want [main]", m[1])
	}
}
