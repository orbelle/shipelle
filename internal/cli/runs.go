package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/orbelle/shipelle/internal/secretname"
)

const maxRuns = 50

func timeCell(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func showRuns(d deps, args []string, stdout, stderr io.Writer) int {
	var limit *int
	fs, envName, asJSON, err := readFlags("runs", args, func(fs *flag.FlagSet) {
		limit = fs.Int("limit", 10, "show at most this many runs, the newest")
	})
	if err != nil || fs.NArg() != 1 || *limit < 1 || *limit > maxRuns {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle runs <app> [--limit 10 (up to 50)] [--env NAME] [--json]")
		return 2
	}
	app := fs.Arg(0)
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := c.Status(ctx, app); err != nil {
		return appFail(stderr, app, label, err)
	}
	res, err := c.Runs(ctx, app, *limit)
	if err != nil {
		return readFail(stderr, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	if len(res.Schedules) == 0 {
		fmt.Fprintf(stdout, "app %s has no schedule in env %s: [[schedules]] in deploy/app.toml gives it one\n", app, label)
		return 0
	}
	for _, s := range res.Schedules {
		fmt.Fprintf(stdout, "schedule %s: %s (UTC)\n", s.Name, s.Schedule)
	}
	if len(res.Runs) == 0 {
		fmt.Fprintln(stdout, "no runs yet")
	}
	for _, r := range res.Runs {
		fmt.Fprintf(stdout, "\n%s  %s  started %s  ended %s  (%s)\n", r.Schedule, orDash(r.Result), timeCell(r.Started), timeCell(r.Ended), r.Run)
		for _, l := range r.Output {
			fmt.Fprintf(stdout, "    %s\n", l)
		}
		if len(r.Output) == 0 {
			fmt.Fprintln(stdout, "    (no output yet: it can take a few minutes to arrive)")
		}
	}
	return 0
}
