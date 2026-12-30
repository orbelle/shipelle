package e2e

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/server"
	"go.yaml.in/yaml/v3"
)

func TestTokenScript(t *testing.T) {
	runScript(t, "token_test.sh", "bash", "sha256sum")
}

func TestEventsScript(t *testing.T) {
	runScript(t, "events_test.sh", "bash", "awk")
}

func TestStartScript(t *testing.T) {
	runScript(t, "start_test.sh", "bash")
}

var fixedPorts = []*regexp.Regexp{
	regexp.MustCompile(`(127\.0\.0\.1|0\.0\.0\.0|localhost|\[::1?\]):[0-9]`),
	regexp.MustCompile(`\b180(80|81|90)\b`),
	regexp.MustCompile(`_PORT(:?[-=]|:\s|\s*\?\?)\s*["']?[0-9]`),
	regexp.MustCompile(`^\s*-\s*["']?[0-9]+:[0-9]+["']?\s*$`),
	regexp.MustCompile(`^\s*published:\s*["']?[0-9]`),
}

func fixedPort(line string) bool {
	for _, p := range fixedPorts {
		if p.MatchString(line) {
			return true
		}
	}
	return false
}

func TestNoFixedPortOfTheMachine(t *testing.T) {
	seen := map[string]bool{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "test-results", "playwright-report":
				return filepath.SkipDir
			}
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		seen[filepath.ToSlash(path)] = true
		for i, line := range strings.Split(string(content), "\n") {
			if fixedPort(line) {
				t.Errorf("%s:%d names a fixed port of the machine: %s", path, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"compose.yaml", "run.sh", "sandbox.sh", "smallest.sh", "bin/clerk-token", "browser/dashboard.spec.ts", "browser/playwright.config.ts"} {
		if !seen[want] {
			t.Errorf("%s was not read", want)
		}
	}
}

func TestFixedPortIsFound(t *testing.T) {
	port := "180" + "90"
	for _, line := range []string{
		"curl http://127.0.0.1" + ":21000/token",
		"const fake = 'http://localhost" + ":21000'",
		"fake=" + port,
		"export E2E_FAKE_PORT" + "=21000",
		`- "127.0.0.1:${E2E_FAKE_PORT` + `:-21000}:8090"`,
		`      - "21000` + `:8090"`,
		"        published" + ": 21000",
	} {
		if !fixedPort(line) {
			t.Errorf("not found: %s", line)
		}
	}
	for _, line := range []string{
		`      - "127.0.0.1:${E2E_FAKE_PORT:?}:8090"`,
		"SHIPELLE_SERVER_ARM_URL: http://fakeazure:8090/arm",
		"e2e-app listening on :8080",
	} {
		if fixedPort(line) {
			t.Errorf("found: %s", line)
		}
	}
}

func TestContainersBelongToTheProject(t *testing.T) {
	content, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	compose := string(content)
	for _, port := range []string{"E2E_SERVER_PORT", "E2E_FAKE_PORT", "E2E_SMALLEST_PORT"} {
		if !strings.Contains(compose, `- "127.0.0.1:${`+port+`:?}:`) {
			t.Errorf("compose.yaml does not publish %s", port)
		}
	}
	for _, shared := range []string{"container_name:", "network_mode:", "external:"} {
		if strings.Contains(compose, shared) {
			t.Errorf("compose.yaml shares %s between runs", shared)
		}
	}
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

var partsOffList = regexp.MustCompile(`(?s)\[ "\$parts_off" = "([^"]*)" \]`)

func TestTheSmallestInstallExpectsThePartsThatAreOff(t *testing.T) {
	content, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct {
			Environment map[string]string
		}
	}
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatal(err)
	}
	env := compose.Services["smallest"].Environment
	cfg, err := server.ConfigFromEnv(func(name string) string {
		return strings.ReplaceAll(env[name], "${E2E_SMALLEST_PORT:?}", "8080")
	})
	if err != nil {
		t.Fatal(err)
	}
	var off []string
	for _, p := range cfg.PartsOff() {
		off = append(off, p.Part)
	}
	script, err := os.ReadFile("smallest.sh")
	if err != nil {
		t.Fatal(err)
	}
	expected := partsOffList.FindStringSubmatch(string(script))
	if expected == nil {
		t.Fatal("smallest.sh does not name the parts that are off")
	}
	if want := strings.Join(off, "\n"); expected[1] != want {
		t.Errorf("smallest.sh expects these parts to be off:\n%s\nthe server says:\n%s", expected[1], want)
	}
}
