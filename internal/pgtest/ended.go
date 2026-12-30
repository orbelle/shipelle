package pgtest

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func removeEnded() error {
	out, err := dockerRun([]string{"ps", "-a", "--filter", "label=" + runLabel, "--format", `{{.ID}} {{.Label "` + runLabel + `"}}`})
	if err != nil {
		return err
	}
	var failures []error
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if id, run, ok := strings.Cut(line, " "); ok && ended(run) {
			failures = append(failures, dockerRemove(id))
		}
	}
	return errors.Join(failures...)
}

func runOf(pid int) string {
	return fmt.Sprintf("%d/%s/%s", pid, started(pid), machine())
}

func ended(run string) bool {
	parts := strings.SplitN(run, "/", 3)
	if len(parts) != 3 || parts[2] != machine() {
		return false
	}
	pid, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil || errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) {
		return true
	}
	return started(pid) != parts[1]
}

func started(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(fields) < 20 || fields[0] == "Z" {
		return ""
	}
	return fields[19]
}

func machine() string {
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	space, _ := os.Readlink("/proc/self/ns/pid")
	return strings.TrimSpace(string(boot)) + "/" + space
}
