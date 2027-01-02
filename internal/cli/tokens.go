package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/secretname"
)

const APITokenEnv = "SHIPELLE_API_TOKEN"

func tokensUsage(stderr io.Writer) int {
	fmt.Fprintln(stderr, "shipelle: usage: shipelle tokens create <app> [--scope deploy|secrets] [--logs] [--name <scope>] [--expiry 90d] [--env NAME] [--json]   a token for one app, shown once")
	fmt.Fprintln(stderr, "  shipelle tokens list <app> [--env NAME] [--json]")
	fmt.Fprintln(stderr, "  shipelle tokens revoke <app> <id> [--env NAME] [--json]")
	fmt.Fprintln(stderr, "  a pipeline sets SHIPELLE_API_TOKEN to the token. A deploy token may run shipelle auth docker, shipelle deploy, shipelle prove and shipelle status for that app only, and shipelle logs too when it is created with --logs.")
	fmt.Fprintln(stderr, "  A secrets token may run shipelle secrets set, import, unset, list and deploy for that app only, never get or export.")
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
			scope = fs.String("scope", "deploy", "what the token may do: deploy (shipelle auth docker, shipelle deploy, shipelle prove, shipelle status) or secrets (shipelle secrets set, import, unset, list, deploy)")
			logs = fs.Bool("logs", false, "let a deploy token also read the logs of its own app, which can hold data of customers (shipelle logs)")
			expiry = fs.String("expiry", "90d", "how long the token lasts: 1h to 365d (for example 24h, 30d)")
		}
	})
	want := map[string]int{"create": 1, "list": 1, "revoke": 2}
	n, known := want[sub]
	if err != nil || !known || fs.NArg() != n {
		return tokensUsage(stderr)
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
	switch sub {
	case "create":
		if *scope != "deploy" && *scope != "secrets" {
			fmt.Fprintf(stderr, "shipelle: --scope must be deploy or secrets, not %q\n", *scope)
			return 2
		}
		if *logs && *scope != "deploy" {
			fmt.Fprintln(stderr, "shipelle: --logs is only for a token with --scope deploy")
			return 2
		}
		tok, err := c.CreateToken(ctx, app, *name, *expiry, *scope, *logs)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: tokens create %s: %v\n", app, err)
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
		fmt.Fprintf(stderr, "shipelle: %s token %s (%s) for app %s in env %s, until %s. It is shown only now: keep it as a pipeline secret named %s. It may run %s for %s only. shipelle tokens revoke %s %s ends it.\n", *scope, tok.ID, tok.Name, app, label, tok.Expires, APITokenEnv, may, app, app, tok.ID)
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
		fmt.Fprintln(tw, "ID\tNAME\tSCOPE\tCREATED BY\tCREATED\tEXPIRES")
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
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, sc, t.CreatedBy, t.Created, exp)
		}
		_ = tw.Flush()
		return 0
	default:
		id := fs.Arg(1)
		if err := c.RevokeToken(ctx, app, id); err != nil {
			fmt.Fprintf(stderr, "shipelle: tokens revoke %s %s: %v\n", app, id, err)
			return 1
		}
		if *asJSON {
			printJSON(stdout, map[string]any{"env": label, "app": app, "id": id, "revoked": true})
			return 0
		}
		fmt.Fprintf(stdout, "revoked deploy token %s of app %s in env %s\n", id, app, label)
		return 0
	}
}
