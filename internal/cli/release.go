package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"regexp"
	"time"

	"github.com/orbelle/shipelle/internal/client"
)

var releaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

const releasePoll = 10 * time.Second

func waitVersion(ctx context.Context, d deps, c client.Client, tag string, timeout time.Duration) (string, bool) {
	wait := d.wait
	if wait == nil {
		wait = sleep
	}
	now := d.now
	if now == nil {
		now = time.Now
	}
	deadline := now().Add(timeout)
	seen := ""
	for {
		if h, err := c.Health(ctx); err == nil {
			seen = h.Version
			if h.Status == "ok" && h.Version == tag {
				return seen, true
			}
		}
		if !now().Before(deadline) || !wait(ctx, releasePoll) {
			return seen, false
		}
	}
}

func releaseCmd(d deps, args []string, stdout, stderr io.Writer) int {
	var noWait *bool
	var timeout *time.Duration
	fs, envName, asJSON, err := readFlags("release", args, func(fs *flag.FlagSet) {
		noWait = fs.Bool("no-wait", false, "return once the server has asked Azure, without waiting for the new version")
		timeout = fs.Duration("timeout", 10*time.Minute, "how long to wait for the server to report the new version")
	})
	if err != nil || fs.NArg() != 1 || *timeout <= 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle release <vX.Y.Z> [--no-wait] [--timeout 10m] [--env NAME] [--json]")
		return 2
	}
	tag := fs.Arg(0)
	if !releaseTag.MatchString(tag) {
		fmt.Fprintf(stderr, "shipelle: %q is not a release tag (vX.Y.Z)\n", tag)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx := context.Background()
	res, err := c.Release(ctx, tag)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: release %s: %v\n", tag, err)
		return 1
	}
	res["env"] = label
	if !*noWait {
		version, live := waitVersion(ctx, d, c, tag, *timeout)
		res["version"] = version
		res["live"] = live
		if !live {
			if *asJSON {
				printJSON(stdout, res)
			}
			fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s still reports version %q after %s, not %s: the release has not taken, and the previous revision may still serve\n", label, version, *timeout, tag)
			return 1
		}
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	from, _ := res["from"].(string)
	if *noWait {
		fmt.Fprintf(stdout, "releasing %s to the shipelle server in env %s (was %s): not waiting\n", tag, label, from)
		return 0
	}
	fmt.Fprintf(stdout, "released %s: the shipelle server in env %s reports it (was %s)\n", tag, label, from)
	return 0
}
