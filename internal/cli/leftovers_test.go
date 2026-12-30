package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEndOfARun(t *testing.T) {
	switch os.Getenv("CLI_TEST_END") {
	case "":
		t.Skip("TestARunLeavesNothing starts it")
	case "fail":
		t.Fatal("the run fails")
	case "panic":
		panic("the run panics")
	}
}

func TestARunLeavesNothing(t *testing.T) {
	for end, passes := range map[string]bool{"pass": true, "fail": false, "panic": false} {
		t.Run(end, func(t *testing.T) {
			tmp := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^(TestCLIDoesNotReachAzure|TestEndOfARun)$", "-test.v")
			cmd.Env = append(append([]string{}, userEnv...), "TMPDIR="+tmp, "CLI_TEST_END="+end)
			out, err := cmd.CombinedOutput()
			if (err == nil) != passes {
				t.Errorf("the run ended with %v: %s", err, out)
			}
			if !strings.Contains(string(out), "--- PASS: TestCLIDoesNotReachAzure") {
				t.Errorf("no go command ran: %s", out)
			}
			left, err := os.ReadDir(tmp)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range left {
				t.Errorf("the run left %s", e.Name())
			}
			_ = exec.Command("chmod", "-R", "u+w", tmp).Run()
		})
	}
}

func TestGoCommandsUseTheCachesOfTheUser(t *testing.T) {
	if os.Getenv("CLI_TEST_CACHES") != "" {
		out, err := goCommand("env", "GOMODCACHE", "GOCACHE").Output()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("caches: %s", strings.Join(strings.Fields(string(out)), " "))
		return
	}
	user := t.TempDir()
	config := filepath.Join(user, "config")
	writeFile(t, filepath.Join(config, "go", "telemetry", "mode"), "off")
	cmd := exec.Command(os.Args[0], "-test.run=^TestGoCommandsUseTheCachesOfTheUser$", "-test.v")
	cmd.Env = append(append([]string{}, userEnv...), "CLI_TEST_CACHES=1", "HOME="+user, "XDG_CONFIG_HOME="+config, "XDG_CACHE_HOME=", "GOPATH=", "GOMODCACHE=", "GOCACHE=", "GOENV=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if want := "caches: " + filepath.Join(user, "go", "pkg", "mod") + " " + user; !strings.Contains(string(out), want) {
		t.Errorf("the go commands do not use the caches of the user %s: %s", user, out)
	}
}
