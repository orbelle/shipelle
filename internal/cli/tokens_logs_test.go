package cli

import (
	"strings"
	"testing"
)

func TestTokensCreateWithLogs(t *testing.T) {
	f := newFakeTokenServer(t)
	d := f.deps(map[string]string{"SHIPELLE_TOKEN": "person-token"})
	code, _, errOut := runCmd(d, "tokens", "create", "hello", "--logs")
	if code != 0 || !strings.Contains(errOut, "It may run shipelle auth docker, shipelle deploy, shipelle prove, shipelle status and shipelle logs for hello only") {
		t.Fatalf("with --logs: %d %q", code, errOut)
	}
	code, out, _ := runCmd(d, "tokens", "create", "hello", "--logs", "--json")
	if code != 0 || !strings.Contains(out, `"logs": true`) {
		t.Fatalf("with --logs --json: %d %q", code, out)
	}
	code, _, errOut = runCmd(d, "tokens", "create", "hello")
	if code != 0 || strings.Contains(errOut, "shipelle logs") {
		t.Fatalf("without --logs: %d %q", code, errOut)
	}
	n := len(f.seen)
	if code, _, errOut := runCmd(d, "tokens", "create", "hello", "--scope", "secrets", "--logs"); code != 2 || !strings.Contains(errOut, "--logs is only for a token with --scope deploy") || len(f.seen) != n {
		t.Fatalf("a secrets token with --logs: %d %q", code, errOut)
	}
}

func TestTokensListShowsWhichMayReadLogs(t *testing.T) {
	f := newFakeTokenServer(t)
	_, out, _ := runCmd(f.deps(map[string]string{"SHIPELLE_TOKEN": "person-token"}), "tokens", "list", "hello")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if got := strings.Contains(line, "deploy, logs"); got != strings.HasPrefix(line, "00112233aabbccdd") {
			t.Errorf("logs shown %v in %q", got, line)
		}
	}
	if !strings.Contains(out, "00112233aabbccdd") {
		t.Fatalf("list: %q", out)
	}
}

func TestHelpNamesTheOptionForLogsInThePipelinePart(t *testing.T) {
	_, part, ok := strings.Cut(topicText("deploy"), "## Deploy from a pipeline")
	if !ok {
		t.Fatal("shipelle help deploy has no part on deploying from a pipeline")
	}
	part, _, _ = strings.Cut(part, "\n## ")
	for _, want := range []string{"shipelle tokens create hello --name ci --logs", "shipelle logs hello", "for its own app only"} {
		if !strings.Contains(part, want) {
			t.Errorf("the part on pipelines lacks %q", want)
		}
	}
}
