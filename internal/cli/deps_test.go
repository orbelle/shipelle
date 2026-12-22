package cli

import (
	"os/exec"
	"strings"
	"testing"
)

func TestCLIDoesNotReachAzure(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "github.com/orbelle/shipelle/cmd/shipelle").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	deps := map[string]bool{}
	for _, p := range strings.Fields(string(out)) {
		deps[p] = true
	}
	if !deps["github.com/orbelle/shipelle/internal/client"] {
		t.Fatalf("go list did not list the CLI's packages: %s", out)
	}
	for _, p := range []string{"github.com/orbelle/shipelle/internal/arm", "github.com/orbelle/shipelle/internal/loganalytics", "github.com/orbelle/shipelle/internal/apps", "github.com/orbelle/shipelle/internal/databases"} {
		if deps[p] {
			t.Errorf("the dev CLI depends on %s: only the shipelle server calls Azure", p)
		}
	}
}
