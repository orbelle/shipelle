package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

func listReleases(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "rollback" {
		return rollbackRelease(d, args[1:], stdout, stderr)
	}
	var app string
	fs, envName, asJSON, err := readFlags("releases", args, func(fs *flag.FlagSet) {
		fs.StringVar(&app, "a", "", "the app")
	})
	if err != nil || fs.NArg() != 0 || app == "" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle releases -a <app> [--env NAME] [--json]")
		return 2
	}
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
	list, err := c.Releases(ctx, app)
	if err != nil {
		return releaseFail(ctx, c, stderr, app, label, err)
	}
	if *asJSON {
		printJSON(stdout, list)
		return 0
	}
	if len(list.Releases) == 0 {
		fmt.Fprintf(stdout, "no releases of %s are recorded in env %s\n", app, label)
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "VERSION\tSERVING\tSTATE\tIMAGE\tDIGEST\tDEPLOYED\tBY")
	for _, r := range list.Releases {
		fmt.Fprintf(tw, "v%d\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Version, yesDash(r.Serving), r.State, r.Image, orDash(r.Digest), r.DeployedAt.UTC().Format(time.RFC3339), r.DeployedBy)
	}
	_ = tw.Flush()
	return 0
}

func releaseFail(ctx context.Context, c client.Client, stderr io.Writer, app, label string, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		if _, serr := c.Status(ctx, app); serr != nil {
			return appFail(stderr, app, label, serr)
		}
	}
	return readFail(stderr, err)
}

func rollbackRelease(d deps, args []string, stdout, stderr io.Writer) int {
	var app string
	var timeout time.Duration
	fs, envName, asJSON, err := readFlags("releases rollback", args, func(fs *flag.FlagSet) {
		fs.StringVar(&app, "a", "", "the app")
		fs.DurationVar(&timeout, "timeout", 10*time.Minute, "how long to wait for the release to be healthy")
	})
	version := 0
	if err == nil && fs.NArg() == 1 {
		version, _ = strconv.Atoi(strings.TrimPrefix(fs.Arg(0), "v"))
	}
	if version < 1 || app == "" || timeout <= 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle releases rollback <version> -a <app> [--timeout 10m] [--env NAME] [--json]")
		return 2
	}
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx := context.Background()
	res, err := untilBuilt(d, timeout, func(revision string, left time.Duration) (client.DeployResult, error) {
		return c.RollbackRelease(ctx, app, version, revision, left)
	})
	if err != nil {
		return releaseFail(ctx, c, stderr, app, label, err)
	}
	secrets := fmt.Sprintf("it uses the present secrets of %s, not those of the time of v%d", app, version)
	out := map[string]any{"env": label, "app": app, "version": version, "image": res.Image, "revision": res.Revision, "previous": res.Previous, "secrets": "present"}
	if res.Sandbox != "" {
		out["sandbox"], out["group"] = res.Sandbox, res.Group
		if *asJSON {
			printJSON(stdout, out)
			return 0
		}
		fmt.Fprintf(stdout, "put v%d of %s back in env %s: sandbox %s in group %s is Running %s as %s, which does not prove that the program in it runs; %s\n", version, app, label, res.Sandbox, res.Group, res.Image, res.Revision, secrets)
		return 0
	}
	got := waitRevision(ctx, d, c, app, res.Revision, 0, timeout)
	reason := "revision " + res.Revision + " is not healthy: " + got.reason
	served, problem := got.healthy, ""
	if served && res.State == client.DeployStaged {
		promoted, err := c.RollbackRelease(ctx, app, version, res.Revision, timeout)
		if err != nil {
			served, reason = false, "revision "+res.Revision+" is healthy but could not take the traffic: "+err.Error()
		}
		problem = promoted.Problem
	}
	out["healthy"], out["health"], out["url"] = got.healthy, got.health, got.url
	if !served {
		sv, rolledBack := rollBack(ctx, c, app, label, res)
		out["serving"], out["rolledBack"] = sv.revision, rolledBack
		if sv.newer != "" {
			out["newer"] = sv.newer
		}
		if *asJSON {
			printJSON(stdout, out)
		}
		fmt.Fprintf(stderr, "shipelle: v%d of %s is not put back in env %s: %s; %s; %s (shipelle logs %s)\n", version, app, label, reason, sv.message, secrets, app)
		return 1
	}
	if problem != "" {
		out["problem"] = problem
		if *asJSON {
			printJSON(stdout, out)
		}
		fmt.Fprintf(stderr, "shipelle: v%d of %s serves all traffic in env %s, but not all of it is put back: %s; %s\n", version, app, label, problem, secrets)
		return 1
	}
	if *asJSON {
		printJSON(stdout, out)
		return 0
	}
	fmt.Fprintf(stdout, "put v%d of %s back in env %s: revision %s runs %s and is healthy at %s; %s\n", version, app, label, res.Revision, res.Image, orDash(got.url), secrets)
	return 0
}
