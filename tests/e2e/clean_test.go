package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const dockerStandin = `#!/usr/bin/env bash
case " $* " in
  *" up "*)
    mktemp -d >/dev/null
    echo cache >>"$STANDIN/containers"
    [ "$STANDIN_UP" != passes ] || exit 0
    [ "$STANDIN_UP" != fails ] || { echo "the engine refuses" >&2; exit 1; }
    sleep 1
    echo server >>"$STANDIN/containers"
    sleep 60 ;;
  *" down "*)
    [ -z "$STANDIN_KEEPS" ] || { echo "the engine keeps it" >&2; exit 1; }
    rm -f "$STANDIN/containers" ;;
  *" ps "*) cat "$STANDIN/containers" 2>/dev/null || true ;;
esac
`

const passingRun = `set -euo pipefail
compose=(docker compose)
. ./clean.sh
. ./start.sh
start_containers
`

func TestARunLeavesNothing(t *testing.T) {
	for _, tool := range []string{"bash", "pgrep"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	for name, c := range map[string]struct {
		args  []string
		up    string
		keeps string
		stop  bool
		want  string
	}{
		"passes":                       {args: []string{"-c", passingRun}, up: "passes"},
		"fails":                        {args: []string{"run.sh"}, up: "fails", want: "E2E FAIL: the containers did not start: the engine refuses"},
		"stopped":                      {args: []string{"run.sh"}, up: "waits", stop: true},
		"passes and cannot be cleaned": {args: []string{"-c", passingRun}, up: "passes", keeps: "yes", want: "E2E FAIL: the clean-up left containers:  the engine keeps it"},
	} {
		t.Run(name, func(t *testing.T) {
			bin, state, tmp := t.TempDir(), t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(dockerStandin), 0o755); err != nil {
				t.Fatal(err)
			}
			containers := filepath.Join(state, "containers")
			said, err := os.Create(filepath.Join(state, "said"))
			if err != nil {
				t.Fatal(err)
			}
			defer said.Close()
			cmd := exec.Command("bash", c.args...)
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+tmp, "STANDIN="+state, "STANDIN_UP="+c.up, "STANDIN_KEEPS="+c.keeps)
			cmd.Stdout, cmd.Stderr = said, said
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if c.stop {
				for range 300 {
					if _, err := os.Stat(containers); err == nil {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			err = cmd.Wait()
			out, readErr := os.ReadFile(said.Name())
			if readErr != nil {
				t.Fatal(readErr)
			}
			if passes := c.want == "" && !c.stop; (err == nil) != passes {
				t.Errorf("the run ended with %v: %s", err, out)
			}
			if !strings.Contains(string(out), c.want) {
				t.Errorf("the run does not say %q: %s", c.want, out)
			}
			if c.stop {
				time.Sleep(1500 * time.Millisecond)
			}
			if left, err := os.ReadFile(containers); err == nil && c.keeps == "" {
				t.Errorf("containers are left: %s", left)
			}
			left, err := os.ReadDir(tmp)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range left {
				t.Errorf("the temporary folder holds %s", e.Name())
			}
		})
	}
}
