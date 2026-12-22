package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/orbelle/shipelle/internal/client"
)

func domains(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "sync" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle domains sync [--env NAME] [--json]   binds <app>.<domain> on every public or private app with the current wildcard certificate")
		return 2
	}
	fs, envName, asJSON, err := readFlags("domains sync", args[1:], nil)
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle domains sync [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	res, err := c.SyncDomains(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if res.Apps == nil {
		res.Apps = []client.DomainsSyncApp{}
	}
	if *asJSON {
		res.Env = label
		printJSON(stdout, res)
	} else {
		fmt.Fprintf(stdout, "apps answer at https://<app>.%s in env %s (certificate %s)\n", res.Domain, label, res.CertificateID)
		if len(res.Apps) == 0 {
			fmt.Fprintf(stdout, "no shipelle apps in env %s\n", label)
		}
		for _, a := range res.Apps {
			switch a.State {
			case "failed":
				fmt.Fprintf(stderr, "shipelle: %s: %s failed: %s\n", a.App, a.Host, a.Error)
			case "skipped":
				fmt.Fprintf(stdout, "%s: skipped (%s)\n", a.App, a.Reason)
			default:
				line := fmt.Sprintf("%s: %s https://%s", a.App, a.State, a.Host)
				if a.Callback != "" {
					line += ", sign-in callback " + a.Callback
				}
				fmt.Fprintln(stdout, line)
			}
		}
	}
	if res.Failed > 0 {
		return 1
	}
	return 0
}
