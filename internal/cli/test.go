package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/client"
)

var testNames = []string{"smoke", "isolation", "control"}

const (
	testPoll      = 10 * time.Second
	notConfigured = "not configured"
)

func parseOnly(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return testNames, nil
	}
	want := map[string]bool{}
	for _, t := range strings.Split(s, ",") {
		t = strings.TrimSpace(t)
		known := false
		for _, k := range testNames {
			known = known || k == t
		}
		if !known {
			return nil, fmt.Errorf("unknown test %q: the tests are smoke, isolation and control", t)
		}
		want[t] = true
	}
	var out []string
	for _, k := range testNames {
		if want[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

func runNamed(ctx context.Context, d deps, c client.Client, test string, timeout time.Duration, progress io.Writer) client.TestRun {
	wait := d.wait
	if wait == nil {
		wait = sleep
	}
	now := d.now
	if now == nil {
		now = time.Now
	}
	started, err := c.StartTest(ctx, test)
	var off *client.TestNotConfiguredError
	if errors.As(err, &off) {
		return client.TestRun{Test: test, Verdict: notConfigured, Reason: off.Message}
	}
	if err != nil {
		return client.TestRun{Test: test, Verdict: "fail", Reason: "could not start: " + err.Error()}
	}
	fmt.Fprintf(progress, "%s: started %s (job %s)\n", test, started.Execution, started.Job)
	deadline := now().Add(timeout)
	last := client.TestRun{Test: test, Job: started.Job, Execution: started.Execution, Verdict: "running"}
	for {
		run, err := c.TestRun(ctx, test, started.Execution)
		if err != nil {
			last.Reason = err.Error()
		} else {
			last = run
			if run.Verdict == "pass" || run.Verdict == "fail" {
				return run
			}
		}
		if !now().Before(deadline) {
			last.Verdict = "fail"
			last.Reason = fmt.Sprintf("no verdict within %s: %s", timeout, last.Reason)
			return last
		}
		if !wait(ctx, testPoll) {
			last.Verdict = "fail"
			last.Reason = "stopped: " + last.Reason
			return last
		}
	}
}

func testCmd(d deps, args []string, stdout, stderr io.Writer) int {
	var only *string
	var timeout *time.Duration
	fs, envName, asJSON, err := readFlags("test", args, func(fs *flag.FlagSet) {
		only = fs.String("only", "", "run only these tests, comma-separated (smoke,isolation,control)")
		timeout = fs.Duration("timeout", 30*time.Minute, "how long to wait for each test's verdict")
	})
	if err != nil || fs.NArg() != 0 || *timeout <= 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle test [--only smoke,isolation,control] [--timeout 30m] [--env NAME] [--json]")
		return 2
	}
	tests, err := parseOnly(*only)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx := context.Background()
	progress := stdout
	if *asJSON {
		progress = stderr
	}
	var results []client.TestRun
	failed, off := []string{}, []string{}
	for _, t := range tests {
		run := runNamed(ctx, d, c, t, *timeout, progress)
		results = append(results, run)
		switch run.Verdict {
		case "pass":
		case notConfigured:
			off = append(off, t)
		default:
			failed = append(failed, t)
		}
		if !*asJSON {
			fmt.Fprintf(stdout, "%s: %s", t, strings.ToUpper(run.Verdict))
			if run.Execution != "" {
				fmt.Fprintf(stdout, " (%s %s)", run.Execution, orNone(run.Status))
			}
			fmt.Fprintf(stdout, ": %s\n", run.Reason)
			for _, l := range run.Lines {
				fmt.Fprintf(stdout, "    %s\n", l)
			}
		}
	}
	ok := len(failed) == 0 && len(off) == 0
	switch {
	case *asJSON:
		printJSON(stdout, map[string]any{"env": label, "passed": ok, "failed": failed, "notConfigured": off, "results": results})
	case len(off) == len(results):
		fmt.Fprintf(stdout, "shipelle test: none is configured in env %s\n", label)
	case ok:
		fmt.Fprintf(stdout, "shipelle test: %d passed in env %s\n", len(results), label)
	default:
		fmt.Fprintf(stdout, "shipelle test: %d passed in env %s", len(results)-len(failed)-len(off), label)
		if len(failed) > 0 {
			fmt.Fprintf(stdout, ", FAILED %s", strings.Join(failed, ", "))
		}
		if len(off) > 0 {
			fmt.Fprintf(stdout, ", not configured %s", strings.Join(off, ", "))
		}
		fmt.Fprintln(stdout)
	}
	if !ok {
		return 1
	}
	return 0
}

func orNone(s string) string {
	if s == "" {
		return "no status"
	}
	return s
}
