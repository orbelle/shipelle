package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	certPoll = 10 * time.Second
	certWait = 20 * time.Minute
)

func certsCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "add" || args[0] == "remove") {
		return certChange(d, args[0], args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, "shipelle: usage: shipelle certs add <domain> -a <app> | remove <domain> -a <app>  [--env NAME] [--json]")
	return 2
}

func certChange(d deps, verb string, args []string, stdout, stderr io.Writer) int {
	var app string
	fs, envName, asJSON, err := readFlags("certs "+verb, args, appFlag(&app))
	if err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || app == "" {
		fmt.Fprintf(stderr, "shipelle: usage: shipelle certs %s <domain> -a <app> [--env NAME] [--json]\n", verb)
		return 2
	}
	domain := fs.Arg(0)
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), certWait)
	defer cancel()
	wait := d.wait
	if wait == nil {
		wait = sleep
	}
	call := c.AddCert
	if verb == "remove" {
		call = c.RemoveCert
	}
	again := fmt.Sprintf("shipelle certs %s %s -a %s --env %s", verb, domain, app, label)
	res, err := call(ctx, app, domain)
	if err == nil && res.State == "pending" {
		fmt.Fprintf(stderr, "waiting for Azure, which can take several minutes to %s %s\n", verb, domain)
	}
	for err == nil && res.State == "pending" && wait(ctx, certPoll) {
		var next client.CertResult
		if next, err = call(ctx, app, domain); err == nil {
			res = next
		}
	}
	if err != nil && ctx.Err() == nil {
		if errors.Is(err, client.ErrNotFound) {
			err = fmt.Errorf("app %s not found in env %s (or the shipelle server does not serve certs yet: it needs a newer shipelle server release)", app, label)
		}
		fmt.Fprintf(stderr, "shipelle: certs %s: %v\n", verb, err)
		return 1
	}
	if *asJSON {
		printJSON(stdout, res)
	}
	switch res.State {
	case "bound":
		if !*asJSON {
			fmt.Fprintf(stdout, "app %s answers at https://%s in env %s\n", app, res.Domain, label)
		}
		return 0
	case "removed":
		if !*asJSON {
			fmt.Fprintf(stdout, "removed %s from app %s in env %s\n", res.Domain, app, label)
		}
		return 0
	case "records":
		if !*asJSON {
			tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TYPE\tNAME\tVALUE")
			for _, r := range res.Records {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Type, r.Name, r.Value)
			}
			_ = tw.Flush()
		}
		fmt.Fprintf(stderr, "shipelle: %s is not added: %s. Make the DNS records above, and then run %s\n", res.Domain, res.Reason, again)
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: Azure has not finished after %s: run %s again to go on\n", certWait, again)
	return 1
}
