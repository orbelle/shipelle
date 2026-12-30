package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

func listReleases(d deps, args []string, stdout, stderr io.Writer) int {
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
	if errors.Is(err, client.ErrNotFound) {
		if _, serr := c.Status(ctx, app); serr != nil {
			return appFail(stderr, app, label, serr)
		}
		return readFail(stderr, err)
	}
	if err != nil {
		return readFail(stderr, err)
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
