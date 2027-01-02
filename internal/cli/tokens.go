package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	APITokenEnv    = "SHIPELLE_API_TOKEN"
	startStopScope = "start-stop"
)

func tokenApps(app string, apps []string, outside int) string {
	if len(apps) == 0 {
		return app
	}
	out := strings.Join(apps, ", ")
	if outside > 0 {
		out += fmt.Sprintf(" and %d outside your limit", outside)
	}
	return out
}

func tokensUsage(stderr io.Writer) int {
	fmt.Fprintln(stderr, "shipelle: usage: shipelle tokens create <app> [--scope deploy|secrets] [--logs] [--name <scope>] [--expiry 90d] [--env NAME] [--json]   a token for one app, shown once")
	fmt.Fprintln(stderr, "  shipelle tokens create <app> [<app>...] --scope start-stop [--name <scope>] [--expiry 90d] [--env NAME] [--json]   a token that only starts and stops the named apps")
	fmt.Fprintln(stderr, "  shipelle tokens list <app> [--env NAME] [--json]")
	fmt.Fprintln(stderr, "  shipelle tokens revoke <app> <id> [--env NAME] [--json]")
	fmt.Fprintln(stderr, "  a pipeline sets SHIPELLE_API_TOKEN to the token. A deploy token may run shipelle auth docker, shipelle deploy, shipelle prove and shipelle status for that app only, and shipelle logs too when it is created with --logs.")
	fmt.Fprintln(stderr, "  A secrets token may run shipelle secrets set, import, unset, list and deploy for that app only, never get or export.")
	fmt.Fprintln(stderr, "  A start-stop token may run shipelle apps, which lists only its apps, shipelle status, shipelle stop and shipelle start for the apps it names, and shipelle env. Revoked at one of its apps, it ends for all of them.")
	fmt.Fprintln(stderr, "  A token carries the limit to named apps of the one who made it. Whoever holds a token that someone without a limit made is not held by a limit.")
	return 2
}

func tokensCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return tokensUsage(stderr)
	}
	sub, rest := args[0], args[1:]
	var name, expiry, scope *string
	var logs *bool
	fs, envName, asJSON, err := readFlags("tokens "+sub, rest, func(fs *flag.FlagSet) {
		if sub == "create" {
			name = fs.String("name", "", "a label for the token, as the pipeline it is for (default: the scope)")
			scope = fs.String("scope", "deploy", "what the token may do: deploy (shipelle auth docker, shipelle deploy, shipelle prove, shipelle status) or secrets (shipelle secrets set, import, unset, list, deploy) or start-stop (shipelle apps, shipelle status, shipelle stop, shipelle start, for one or more apps)")
			logs = fs.Bool("logs", false, "let a deploy token also read the logs of its own app, which can hold data of customers (shipelle logs)")
			expiry = fs.String("expiry", "90d", "how long the token lasts: 1h to 365d (for example 24h, 30d)")
		}
	})
	want := map[string]int{"create": 1, "list": 1, "revoke": 2}
	n, known := want[sub]
	if err != nil || !known || fs.NArg() != n && (sub != "create" || fs.NArg() < n) {
		return tokensUsage(stderr)
	}
	app, named := fs.Arg(0), fs.Args()
	if sub != "create" {
		named = named[:1]
	}
	for _, a := range named {
		if err := secretname.CheckApp(a); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	switch sub {
	case "create":
		if *scope != "deploy" && *scope != "secrets" && *scope != startStopScope {
			fmt.Fprintf(stderr, "shipelle: --scope must be deploy, secrets or start-stop, not %q\n", *scope)
			return 2
		}
		if len(named) > 1 && *scope != startStopScope {
			fmt.Fprintln(stderr, "shipelle: only a token with --scope start-stop takes more than one app")
			return 2
		}
		if *logs && *scope != "deploy" {
			fmt.Fprintln(stderr, "shipelle: --logs is only for a token with --scope deploy")
			return 2
		}
		tok, err := c.CreateToken(ctx, app, *name, *expiry, *scope, *logs, named[1:]...)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: tokens create %s: %v\n", strings.Join(named, " "), err)
			return 1
		}
		if *asJSON {
			printJSON(stdout, tok)
			return 0
		}
		fmt.Fprintln(stdout, tok.Token)
		may := "shipelle auth docker, shipelle deploy, shipelle prove and shipelle status"
		if tok.Logs {
			may = "shipelle auth docker, shipelle deploy, shipelle prove, shipelle status and shipelle logs"
		}
		if *scope == "secrets" {
			may = "shipelle secrets set, import, unset, list and deploy, never get or export,"
		}
		if *scope == startStopScope {
			may = "shipelle env, shipelle apps, shipelle status, shipelle stop and shipelle start"
		}
		apps := strings.Join(named, ", ")
		fmt.Fprintf(stderr, "shipelle: %s token %s (%s) for app %s in env %s, until %s. It is shown only now: keep it as a pipeline secret named %s. It may run %s for %s only. shipelle tokens revoke %s %s ends it.\n", *scope, tok.ID, tok.Name, apps, label, tok.Expires, APITokenEnv, may, apps, app, tok.ID)
		return 0
	case "list":
		list, err := c.ListTokens(ctx, app)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: tokens list %s: %v\n", app, err)
			return 1
		}
		if *asJSON {
			printJSON(stdout, list)
			return 0
		}
		if len(list.Tokens) == 0 {
			fmt.Fprintf(stdout, "app %s in env %s has no tokens (shipelle tokens create %s)\n", app, label, app)
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tSCOPE\tCREATED BY\tCREATED\tEXPIRES\tAPPS")
		for _, t := range list.Tokens {
			exp := t.Expires
			if t.Expired {
				exp += " (expired)"
			}
			sc := t.Scope
			if sc == "" {
				sc = "deploy"
			}
			if t.Logs {
				sc += ", logs"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, sc, t.CreatedBy, t.Created, exp, tokenApps(app, t.Apps, t.AppsOutside))
		}
		_ = tw.Flush()
		return 0
	default:
		id := fs.Arg(1)
		gone, err := c.RevokeToken(ctx, app, id)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: tokens revoke %s %s: %v\n", app, id, err)
			return 1
		}
		if *asJSON {
			gone.Env, gone.App, gone.ID, gone.Revoked = label, app, id, true
			printJSON(stdout, gone)
			return 0
		}
		if gone.Scope == startStopScope {
			fmt.Fprintf(stdout, "revoked start-stop token %s in env %s for all of its apps: %s\n", id, label, tokenApps(app, gone.Apps, gone.AppsOutside))
			return 0
		}
		fmt.Fprintf(stdout, "revoked deploy token %s of app %s in env %s\n", id, app, label)
		return 0
	}
}
