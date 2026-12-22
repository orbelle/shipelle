package cli

import (
	"bytes"
	"strings"
	"testing"
)

func run(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := runWith(deps{}, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestVersionFlag(t *testing.T) {
	code, out, _ := run("--version")
	if code != 0 || out != "shipelle dev\n" {
		t.Fatalf("--version: code %d, output %q", code, out)
	}
}

func TestVersionCommand(t *testing.T) {
	code, out, _ := run("version")
	if code != 0 || out != "shipelle dev\n" {
		t.Fatalf("version: code %d, output %q", code, out)
	}
}

func TestVersionStamped(t *testing.T) {
	old := Version
	Version = "v1.2.3"
	defer func() { Version = old }()
	_, out, _ := run("--version")
	if out != "shipelle v1.2.3\n" {
		t.Fatalf("stamped version: output %q", out)
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}, {}} {
		code, out, _ := run(args...)
		if code != 0 {
			t.Fatalf("%v: code %d", args, code)
		}
		for _, c := range commands() {
			if !strings.Contains(out, c.name) || !strings.Contains(out, c.summary) {
				t.Fatalf("%v: help does not list %s: %q", args, c.name, out)
			}
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	code, out, errOut := run("nope")
	if code != 2 {
		t.Fatalf("unknown command: code %d", code)
	}
	if out != "" || !strings.Contains(errOut, "unknown command \"nope\"") || !strings.Contains(errOut, "Usage:") {
		t.Fatalf("unknown command: stdout %q, stderr %q", out, errOut)
	}
}

func TestUnknownFlag(t *testing.T) {
	code, _, errOut := run("--nope")
	if code != 2 || !strings.Contains(errOut, "Usage:") {
		t.Fatalf("unknown flag: code %d, stderr %q", code, errOut)
	}
}
