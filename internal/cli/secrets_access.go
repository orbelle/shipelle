package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

var agentMarkers = []struct{ env, tool string }{
	{"SHIPELLE_AGENT", ""},
	{"AI_AGENT", ""},
	{"CLAUDECODE", "claude-code"},
	{"CURSOR_AGENT", "cursor"},
	{"GEMINI_CLI", "gemini"},
	{"CODEX_SANDBOX", "codex"},
	{"SATELLE_SESSION", "satelle"},
}

var agentNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

func agentOf(getenv func(string) string) string {
	for _, m := range agentMarkers {
		v := strings.TrimSpace(getenv(m.env))
		if v == "" || v == "0" || strings.EqualFold(v, "false") {
			continue
		}
		if m.tool != "" {
			return m.tool
		}
		if v = strings.ToLower(v); agentNamePattern.MatchString(v) {
			return v
		}
		return "agent"
	}
	return ""
}

func accessUsage(stderr io.Writer) int {
	fmt.Fprintln(stderr, "shipelle: usage:")
	fmt.Fprintln(stderr, "  shipelle secrets access <app> [--env NAME] [--json]                        the app's default and its operator-only secrets")
	fmt.Fprintln(stderr, "  shipelle secrets access <app> <NAME>... --operator-only|--all [--json]     mark secrets operator only (never read by an agent), or open them again")
	fmt.Fprintln(stderr, "  shipelle secrets access <app> --default operator|all [--json]              the app's default for its keys")
	fmt.Fprintln(stderr, "  shipelle secrets access --global ...                                       the same for the environment's global secrets")
	fmt.Fprintln(stderr, "  an agent may mark secrets operator only, but only a person opens them again (--all, --default all)")
	return 2
}

func secretsAccess(d deps, args []string, stdout, stderr io.Writer) int {
	var global, opOnly, all *bool
	var def *string
	fs, envName, asJSON, err := readFlags("secrets access", args, func(fs *flag.FlagSet) {
		global = fs.Bool("global", false, "the environment's global secrets")
		opOnly = fs.Bool("operator-only", false, "mark the named secrets operator only: an agent never reads or exports them")
		all = fs.Bool("all", false, "let agents read the named secrets again (a person only)")
		def = fs.String("default", "", "the scope's default: operator (every key operator only) or all")
	})
	if err != nil {
		return accessUsage(stderr)
	}
	pos := fs.Args()
	app, label := "", "global"
	if !*global {
		if len(pos) == 0 {
			return accessUsage(stderr)
		}
		app, label, pos = pos[0], pos[0], pos[1:]
		if err := secretname.CheckApp(app); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	if *opOnly && *all {
		fmt.Fprintln(stderr, "shipelle: --operator-only and --all exclude each other")
		return 2
	}
	if (*opOnly || *all) != (len(pos) > 0) {
		return accessUsage(stderr)
	}
	switch *def {
	case "", "all", "operator":
	case "operator-only":
		*def = "operator"
	default:
		fmt.Fprintf(stderr, "shipelle: --default must be operator or all, not %q\n", *def)
		return 2
	}
	var names []string
	for _, n := range pos {
		s, err := secretname.Normalize(n)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: %q: %v\n", n, err)
			return 2
		}
		names = append(names, s)
	}
	c, envLabel, err := secretsClient(d, *envName)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var a client.SecretAccess
	if len(names) == 0 && *def == "" {
		a, err = c.Access(ctx, app)
	} else {
		ch := client.AccessChange{Default: *def}
		if *opOnly {
			ch.OperatorOnly = names
		} else {
			ch.All = names
		}
		a, err = c.SetAccess(ctx, app, ch)
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: secrets access %s: %v\n", label, err)
		return 1
	}
	if *asJSON {
		printJSON(stdout, map[string]any{"env": envLabel, "app": label, "default": a.Default, "operator_only": a.OperatorOnly})
		return 0
	}
	fmt.Fprintf(stdout, "%s in env %s: default %s\n", label, envLabel, accessWords(a.Default))
	if len(a.OperatorOnly) == 0 {
		fmt.Fprintln(stdout, "no secret marked operator only")
		return 0
	}
	fmt.Fprintf(stdout, "operator only: %s\n", strings.Join(a.OperatorOnly, ", "))
	return 0
}

func accessWords(def string) string {
	if def == "operator" {
		return "operator only (no agent reads any key)"
	}
	return "all (agents read every key not marked operator only)"
}

func markOperatorOnly(ctx context.Context, c client.Client, app string, names []string) error {
	_, err := c.SetAccess(ctx, app, client.AccessChange{OperatorOnly: names})
	return err
}

func settingsCmd(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("settings", args, nil)
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle settings [--env NAME] [--json]   whether an agent may read secret values with your sign-in, and why; change it on the dashboard's Settings page")
		return 2
	}
	c, envLabel, err := secretsClient(d, *envName)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err := c.Settings(ctx)
	if err != nil {
		return readFail(stderr, err)
	}
	if *asJSON {
		printJSON(stdout, s)
		return 0
	}
	verdict := "allowed"
	if s.Effective.Agents == "deny" {
		verdict = "denied"
	}
	agent := s.Agent
	if agent == "" {
		agent = "none (a person)"
	}
	companyLine := "default " + s.Company.Default
	if s.Company.DenyAll {
		companyLine += ", deny for every user"
	}
	fmt.Fprintf(stdout, "env             %s\ncaller          %s\nthis run        %s\nagents          %s, by %s\nyour setting    %s\ncompany         %s\nadmin           %v\n", envLabel, s.Caller, agent, verdict, s.Effective.By, s.User.Agents, companyLine, s.Admin)
	return 0
}
