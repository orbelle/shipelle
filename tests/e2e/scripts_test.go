package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestTokenScript(t *testing.T) {
	runScript(t, "token_test.sh", "bash", "sha256sum")
}

func TestEventsScript(t *testing.T) {
	runScript(t, "events_test.sh", "bash", "awk")
}

func runScript(t *testing.T, name string, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	script, err := filepath.Abs(name)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", script).CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatalf("tests/e2e/%s: %v", name, err)
	}
}

var apiCall = regexp.MustCompile(`(?:curl|request\.[a-z]+\().*/v1/|^api\(\)`)

func TestEveryCallToTheAPISendsTheMark(t *testing.T) {
	found := map[string]int{}
	for _, pattern := range []string{"*.sh", "browser/*.ts", "browser/live/*.ts"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(string(b), "\n") {
				if !apiCall.MatchString(line) {
					continue
				}
				found[file]++
				if !strings.Contains(line, "X-Shipelle-Client") {
					t.Errorf("tests/e2e/%s:%d calls the API without the mark: %s", file, i+1, line)
				}
			}
		}
	}
	if found["run.sh"] != 3 || found["browser/live/agent.spec.ts"] != 1 {
		t.Errorf("the calls found: %v", found)
	}
}
