package pgtest

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func idleArgs(port int) []string {
	args := RunArgs(fmt.Sprintf("shipelle-pgtest-%d-%d", os.Getpid(), port), port, Image)
	return append(append([]string{"run", "--entrypoint", "sleep"}, args[1:]...), "300")
}

func TestHoldAContainer(t *testing.T) {
	if os.Getenv("PGTEST_HOLD") == "" {
		t.Skip("TestTheNextRunRemovesTheContainersOfStoppedRuns starts it")
	}
	port, err := PickFreePort(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := dockerRun(idleArgs(port))
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("holds " + strings.TrimSpace(id) + "\n")
	time.Sleep(5 * time.Minute)
}

func holdAContainer(t *testing.T) (string, *exec.Cmd) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldAContainer$")
	cmd.Env = append(os.Environ(), "PGTEST_HOLD=1")
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	id := ""
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if id != "" {
			if err := dockerRemove(id); err != nil {
				t.Error(err)
			}
		}
	})
	lines := bufio.NewReader(out)
	for {
		line, err := lines.ReadString('\n')
		if held, ok := strings.CutPrefix(line, "holds "); ok {
			id = strings.TrimSpace(held)
			return id, cmd
		}
		if err != nil {
			rest, _ := io.ReadAll(lines)
			t.Fatalf("the run holds no container: %v: %s%s", err, line, rest)
		}
	}
}

func listed(t *testing.T, id string) bool {
	t.Helper()
	out, err := dockerRun([]string{"ps", "-a", "-q", "--filter", "id=" + id})
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out) != ""
}

func TestTheNextRunRemovesTheContainersOfStoppedRuns(t *testing.T) {
	if !DockerAvailable() {
		t.Skip("docker is not installed")
	}
	beside, _ := holdAContainer(t)
	var stopped []string
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		id, cmd := holdAContainer(t)
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		stopped = append(stopped, id)
	}
	next, err := Start(Image)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range stopped {
		if listed(t, id) {
			t.Errorf("container %s of a stopped run is left", id)
		}
	}
	if !listed(t, beside) {
		t.Errorf("container %s of a run that goes on was removed", beside)
	}
	if code := next.Finish(0); code != 0 || listed(t, next.ID) {
		t.Errorf("the run ended with %d and container %s listed: %v", code, next.ID, listed(t, next.ID))
	}
}

func TestEnded(t *testing.T) {
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	own := runOf(os.Getpid())
	for run, want := range map[string]bool{
		own:                           false,
		runOf(gone.Process.Pid):       true,
		runOf(gone.Process.Pid) + "x": false,
		"":                            false,
		"abc/1/" + machine():          false,
	} {
		if got := ended(run); got != want {
			t.Errorf("ended(%q) = %v, want %v", run, got, want)
		}
	}
	if started(os.Getpid()) != "" {
		if reused := strings.Replace(own, "/"+started(os.Getpid())+"/", "/1/", 1); !ended(reused) {
			t.Errorf("%q is the run of an earlier process with the same number, and has not ended", reused)
		}
	}
}

func TestAFailedCleanUpFailsTheRun(t *testing.T) {
	bin := t.TempDir()
	standin := "#!/bin/sh\n[ \"$1\" = rm ] || { echo '[]'; exit 0; }\necho 'the engine refuses' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(standin), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	pause, stderr := removePause, os.Stderr
	t.Cleanup(func() { removePause, os.Stderr = pause, stderr })
	removePause = 0
	said, err := os.Create(filepath.Join(bin, "said"))
	if err != nil {
		t.Fatal(err)
	}
	defer said.Close()
	os.Stderr = said
	for code, want := range map[int]int{0: 1, 1: 1, 2: 2} {
		if got := (Container{ID: "abc123"}).Finish(code); got != want {
			t.Errorf("a run that ended with %d and left its container ends with %d, want %d", code, got, want)
		}
	}
	out, err := os.ReadFile(said.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"container abc123 is left", "the engine refuses"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the run does not say %q: %s", want, out)
		}
	}
	if got := (Container{}).Finish(0); got != 0 {
		t.Errorf("a run without a container ends with %d", got)
	}
}
