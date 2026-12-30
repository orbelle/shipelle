package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

func secretsUsage(stderr io.Writer) int {
	fmt.Fprintln(stderr, "shipelle: usage:")
	fmt.Fprintln(stderr, "  shipelle secrets list <app> [--env NAME] [--json]                      names and digests, never values")
	fmt.Fprintln(stderr, "  shipelle secrets get <app> <NAME> [--reveal] [--env NAME] [--json]   masked unless stdout is a terminal or --reveal")
	fmt.Fprintln(stderr, "  shipelle secrets set <app> <NAME> [--stage] [--env NAME] [--json]      value on stdin")
	fmt.Fprintln(stderr, "  shipelle secrets import <app> [--stage] [--env NAME] [--json]          NAME=VALUE lines on stdin")
	fmt.Fprintln(stderr, "  shipelle secrets unset <app> <NAME>... [--stage] [--env NAME] [--json]")
	fmt.Fprintln(stderr, "  shipelle secrets deploy <app> [--env NAME] [--json]                    rolls a new revision with the app's secrets")
	fmt.Fprintln(stderr, "  shipelle secrets export <app> [--format dotenv|json] [--reveal] [--env NAME]   every secret of the app with its value, on stdout; --reveal when stdout is not a terminal")
	fmt.Fprintln(stderr, "  shipelle secrets access <app> [<NAME>... --operator-only|--all] [--default operator|all] [--env NAME] [--json]   which secrets an agent never reads (operator only)")
	fmt.Fprintln(stderr, "  shipelle secrets set|import ... --operator-only                           mark the secrets operator only as they are stored")
	fmt.Fprintln(stderr, "  shipelle secrets sync [<app>] [--dir . | --config <file>] [--env NAME] [--json]   also mounts the secrets deploy/app.toml (or the --config file) declares as files in /mnt/secrets")
	fmt.Fprintln(stderr, "  shipelle secrets list|get|set|import|unset|export --global ...           the environment's global secrets, no app argument")
	fmt.Fprintln(stderr, "  shipelle secrets sync --global [--env NAME] [--json]                      rolls every app with its secrets and the global ones")
	fmt.Fprintln(stderr, "  every secret of the app is an environment variable NAME; set, import and unset roll a new revision, --stage skips it")
	fmt.Fprintln(stderr, "  a deploy gives the app every stored secret, or fails with the name of one it cannot read or that deploy/app.toml declares and is not set")
	fmt.Fprintln(stderr, "  every app also gets each global secret; an app's own secret of the same name wins")
	return 2
}

func (d deps) getenvOr() func(string) string {
	if d.getenv != nil {
		return d.getenv
	}
	return os.Getenv
}

func stdinIsTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func secrets(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return secretsUsage(stderr)
	}
	sub, rest := args[0], args[1:]
	if sub == "sync" {
		return secretsSync(d, rest, stdout, stderr)
	}
	if sub == "export" {
		return secretsExport(d, rest, stdout, stderr)
	}
	if sub == "access" {
		return secretsAccess(d, rest, stdout, stderr)
	}
	var reveal, stage *bool
	opOnly := new(bool)
	global := new(bool)
	fs, envName, asJSON, err := readFlags("secrets "+sub, rest, func(fs *flag.FlagSet) {
		global = fs.Bool("global", false, "the environment's global secrets, which every app gets")
		switch sub {
		case "get":
			reveal = fs.Bool("reveal", false, "print the value even when stdout is not a terminal")
		case "set", "import", "unset":
			stage = fs.Bool("stage", false, "store the change without rolling a new revision (shipelle secrets deploy rolls it out)")
		}
		if sub == "set" || sub == "import" {
			opOnly = fs.Bool("operator-only", false, "mark the secrets operator only, before their values are stored: an agent never reads or exports them")
		}
	})
	if err != nil {
		return secretsUsage(stderr)
	}
	pos := fs.Args()
	if *global {
		if sub == "deploy" && len(pos) == 0 {
			return globalRoll(d, *envName, *asJSON, stdout, stderr)
		}
		pos = append([]string{""}, pos...)
	}
	switch {
	case sub == "list" && len(pos) == 1, sub == "deploy" && len(pos) == 1, sub == "get" && len(pos) == 2, sub == "set" && len(pos) == 2, sub == "import" && len(pos) == 1, sub == "unset" && len(pos) >= 2:
	default:
		return secretsUsage(stderr)
	}
	app := pos[0]
	if !*global {
		if err := secretname.CheckApp(app); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	label := app
	if *global {
		label = "global"
	}
	stored := map[string]string{}
	for _, n := range pos[1:] {
		s, err := secretname.Normalize(n)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: %q: %v\n", n, err)
			return 2
		}
		stored[n] = s
	}
	var pairs [][2]string
	switch sub {
	case "set":
		if stdinIsTerminal(d.stdin) {
			fmt.Fprintf(stderr, "shipelle: secrets set reads the value from stdin, never from an argument: printf '%%s' \"$VALUE\" | shipelle secrets set %s %s\n", app, pos[1])
			return 2
		}
		raw, err := io.ReadAll(io.LimitReader(orEmpty(d.stdin), 32*1024))
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: reading stdin: %v\n", err)
			return 1
		}
		value := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		if value == "" {
			fmt.Fprintln(stderr, "shipelle: empty value on stdin")
			return 2
		}
		pairs = [][2]string{{pos[1], value}}
	case "import":
		if stdinIsTerminal(d.stdin) {
			fmt.Fprintf(stderr, "shipelle: secrets import reads name=value lines from stdin: shipelle secrets import %s < secrets.env\n", app)
			return 2
		}
		pairs, err = parseImport(orEmpty(d.stdin))
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	c, envLabel, err := secretsClient(d, *envName)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute+time.Duration(len(pairs))*time.Minute)
	defer cancel()
	if (sub == "set" || sub == "import" || sub == "unset") && !*global && !*stage {
		if by := protectedBy(ctx, c, app); by != "" {
			fmt.Fprintf(stderr, "shipelle: refusing to %s secrets of %s: it is protected (%s), so shipelle does not roll it; nothing is stored. --stage stores a value without a roll, for a secret the app reads itself\n", sub, app, by)
			return 1
		}
	}
	switch sub {
	case "list":
		list, err := c.Secrets(ctx, app)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 1
		}
		names := make([]string, 0, len(list))
		for _, s := range list {
			names = append(names, s.Name)
		}
		if *asJSON {
			printJSON(stdout, map[string]any{"env": envLabel, "app": label, "names": names, "secrets": list})
			return 0
		}
		if len(list) == 0 {
			fmt.Fprintf(stdout, "no secrets for %s in env %s\n", label, envLabel)
			return 0
		}
		for _, s := range list {
			shown := s.Env
			if shown == "" {
				shown = s.Name
			}
			from := ""
			if s.Source == "global" && !*global {
				from = "  (global)"
			}
			if s.OperatorOnly == "true" {
				from += "  (operator only)"
			}
			if s.Digest == "" {
				fmt.Fprintln(stdout, shown+from)
				continue
			}
			fmt.Fprintf(stdout, "%-32s sha256:%s%s\n", shown, s.Digest, from)
		}
		return 0
	case "deploy":
		res, err := c.DeploySecrets(ctx, app)
		var box *client.SandboxError
		if errors.As(err, &box) {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 1
		}
		rs := rollState(app, res, err)
		if *asJSON {
			printJSON(stdout, map[string]any{"env": envLabel, "app": app, "restart": rs.state, "revision": rs.revision, "secrets": res.Secrets})
		} else if rs.note != "" {
			fmt.Fprintln(stdout, rs.note)
		}
		if rs.state == "not-deployed" {
			return 1
		}
		return restartCode(rs)
	case "get":
		value, err := c.Get(ctx, app, stored[pos[1]])
		if errors.Is(err, client.ErrNotFound) {
			fmt.Fprintf(stderr, "shipelle: no secret %s for %s in env %s\n", pos[1], label, envLabel)
			return 1
		}
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 1
		}
		show := *reveal || d.terminal(stdout)
		if show && d.getenvOr()("SHIPELLE_NO_REVEAL") != "" {
			fmt.Fprintln(stderr, "shipelle: SHIPELLE_NO_REVEAL is set: the value is masked")
			show = false
		}
		sum := sha256.Sum256([]byte(value))
		digest := hex.EncodeToString(sum[:])[:12]
		switch {
		case *asJSON && show:
			printJSON(stdout, map[string]any{"env": envLabel, "app": label, "name": pos[1], "value": value})
		case *asJSON:
			printJSON(stdout, map[string]any{"env": envLabel, "app": label, "name": pos[1], "masked": true, "length": len(value), "sha256": digest})
		case show:
			fmt.Fprintln(stdout, value)
		default:
			fmt.Fprintf(stdout, "masked (%d bytes, sha256:%s); --reveal prints it\n", len(value), digest)
		}
		return 0
	case "set", "import":
		if *opOnly {
			var names []string
			for _, p := range pairs {
				name, _ := secretname.Normalize(p[0])
				names = append(names, name)
			}
			if err := markOperatorOnly(ctx, c, app, names); err != nil {
				fmt.Fprintf(stderr, "shipelle: marking %s operator only: %v; nothing is stored\n", strings.Join(names, ", "), err)
				return 1
			}
		}
		var done []string
		for _, p := range pairs {
			name, _ := secretname.Normalize(p[0])
			if err := c.Set(ctx, app, name, p[1]); err != nil {
				fmt.Fprintf(stderr, "shipelle: set %s: %v\n", p[0], err)
				return 1
			}
			done = append(done, p[0])
		}
		if *global {
			return report(stdout, *asJSON, envLabel, label, "set", done, nil, globalState(len(done) > 0))
		}
		return report(stdout, *asJSON, envLabel, app, "set", done, nil, restartState(ctx, c, app, *stage, len(done) > 0))
	default:
		var done, missing []string
		for _, n := range pos[1:] {
			err := c.Unset(ctx, app, stored[n])
			switch {
			case errors.Is(err, client.ErrNotFound):
				missing = append(missing, n)
			case err != nil:
				fmt.Fprintf(stderr, "shipelle: unset %s: %v\n", n, err)
				return 1
			default:
				done = append(done, n)
			}
		}
		rs := globalState(len(done) > 0)
		if !*global {
			rs = restartState(ctx, c, app, *stage, len(done) > 0)
		}
		code := report(stdout, *asJSON, envLabel, label, "unset", done, missing, rs)
		if len(missing) > 0 {
			if !*asJSON {
				fmt.Fprintf(stderr, "shipelle: no such secret for %s: %s\n", label, strings.Join(missing, ", "))
			}
			return 1
		}
		return code
	}
}

func secretsSync(d deps, args []string, stdout, stderr io.Writer) int {
	var cf *configFile
	var global *bool
	fs, envName, asJSON, err := readFlags("secrets sync", args, func(fs *flag.FlagSet) {
		cf = configFlags(fs, "the app repo holding deploy/app.toml")
		global = fs.Bool("global", false, "roll a new revision on every app with the environment's secrets")
	})
	if err != nil || fs.NArg() > 1 || (*global && fs.NArg() != 0) {
		return secretsUsage(stderr)
	}
	if *global {
		return globalRoll(d, *envName, *asJSON, stdout, stderr)
	}
	if cf.both() {
		fmt.Fprintf(stderr, "shipelle: %v\n", errDirAndConfig)
		return 2
	}
	raw, err := cf.read()
	if err != nil {
		reportConfigFileError(stderr, cf.label(), err)
		return 1
	}
	e, err := d.namedEnvironment(*envName)
	if err != nil {
		return reportOpen(stderr, err)
	}
	cfg, err := appconfig.Parse(string(raw), e.name)
	if err != nil {
		reportConfigFileError(stderr, cf.label(), err)
		return 1
	}
	app := cfg.Name
	if fs.NArg() == 1 && fs.Arg(0) != app {
		fmt.Fprintf(stderr, "shipelle: %s names app %s, not %s\n", cf.label(), app, fs.Arg(0))
		return 2
	}
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	names := cfg.Secrets
	if names == nil {
		names = []string{}
	}
	c, envLabel, code := d.openNamed(e, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := c.Sync(ctx, app, names)
	var missing *client.MissingSecretsError
	switch {
	case errors.As(err, &missing):
		if *asJSON {
			printJSON(stdout, map[string]any{"env": envLabel, "app": app, "missing": missing.Missing})
		}
		fmt.Fprintf(stderr, "shipelle: %s declares secrets not set in env %s: %s (shipelle secrets set %s <name>)\n", cf.label(), envLabel, strings.Join(missing.Missing, ", "), app)
		return 1
	case errors.Is(err, client.ErrNotFound):
		fmt.Fprintf(stderr, "shipelle: app %s is not deployed in env %s, or the shipelle server does not serve secrets sync yet\n", app, envLabel)
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if res.Names == nil {
		res.Names = []string{}
	}
	if res.Restarted == nil {
		res.Restarted = []string{}
	}
	if *asJSON {
		printJSON(stdout, map[string]any{"env": envLabel, "app": app, "names": res.Names, "secrets": res.Secrets, "mount": res.Mount, "newRevision": res.NewRevision, "restarted": res.Restarted})
		return 0
	}
	if len(res.Names) == 0 {
		fmt.Fprintf(stdout, "%s declares no secrets: %s in env %s now has none\n", cf.label(), app, envLabel)
		return 0
	}
	for _, n := range res.Names {
		fmt.Fprintf(stdout, "synced %s -> %s/%s\n", n, res.Mount, n)
	}
	if res.NewRevision {
		fmt.Fprintf(stdout, "%s rolls out a new revision with the secrets mounted\n", app)
	} else {
		fmt.Fprintf(stdout, "restarted %s (%s)\n", app, strings.Join(res.Restarted, ", "))
	}
	return 0
}

func globalState(changed bool) restartOutcome {
	if !changed {
		return restartOutcome{"none", "", ""}
	}
	return restartOutcome{"global", "every app gets it on its next deploy; shipelle secrets sync --global rolls every app now", ""}
}

func globalRoll(d deps, envName string, asJSON bool, stdout, stderr io.Writer) int {
	c, envLabel, err := secretsClient(d, envName)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return exitFor(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	res, err := c.DeployGlobalSecrets(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if res.Apps == nil {
		res.Apps = []client.GlobalDeployApp{}
	}
	if asJSON {
		printJSON(stdout, map[string]any{"env": envLabel, "apps": res.Apps, "failed": res.Failed})
	} else if len(res.Apps) == 0 {
		fmt.Fprintf(stdout, "no shipelle apps in env %s\n", envLabel)
	}
	for _, a := range res.Apps {
		switch {
		case asJSON:
		case a.Error != "":
			fmt.Fprintf(stderr, "shipelle: %s: %s\n", a.App, a.Error)
		default:
			fmt.Fprintf(stdout, "%s rolls out revision %s\n", a.App, a.Revision)
		}
	}
	if res.Failed > 0 {
		return 1
	}
	return 0
}

type restartOutcome struct {
	state, note, revision string
}

func protectedBy(ctx context.Context, c client.Client, app string) string {
	st, err := c.Status(ctx, app)
	if err != nil || !st.Protected {
		return ""
	}
	if st.ProtectedBy == "" {
		return "protected"
	}
	return st.ProtectedBy
}

func restartState(ctx context.Context, c client.Client, app string, stage, changed bool) restartOutcome {
	switch {
	case !changed:
		return restartOutcome{"none", "", ""}
	case stage:
		return restartOutcome{"staged", "staged: shipelle secrets deploy " + app + " rolls it out as a new revision", ""}
	}
	res, err := c.DeploySecrets(ctx, app)
	return rollState(app, res, err)
}

func rollState(app string, res client.SecretsDeployResult, err error) restartOutcome {
	var box *client.SandboxError
	switch {
	case errors.As(err, &box):
		return restartOutcome{"staged", "staged: " + app + " runs as a sandbox, which gets it with the next shipelle deploy", ""}
	case errors.Is(err, client.ErrNotFound):
		return restartOutcome{"not-deployed", "app " + app + " is not deployed yet: the secret is ready for its first deploy", ""}
	case err != nil:
		return restartOutcome{"failed", "rolling a new revision failed: " + err.Error() + " (the secrets are stored; run shipelle secrets deploy " + app + ")", ""}
	}
	vars := "none"
	if len(res.Vars) > 0 {
		vars = strings.Join(res.Vars, ", ")
	}
	return restartOutcome{"done", app + " rolls out revision " + res.Revision + " with its secrets as environment variables: " + vars, res.Revision}
}

func report(stdout io.Writer, asJSON bool, envLabel, app, action string, done, missing []string, rs restartOutcome) int {
	if done == nil {
		done = []string{}
	}
	if asJSON {
		out := map[string]any{"env": envLabel, "app": app, action: done, "restart": rs.state}
		if rs.revision != "" {
			out["revision"] = rs.revision
		}
		if missing != nil {
			out["missing"] = missing
		}
		printJSON(stdout, out)
		return restartCode(rs)
	}
	for _, n := range done {
		fmt.Fprintf(stdout, "%s %s\n", action, n)
	}
	if rs.note != "" {
		fmt.Fprintln(stdout, rs.note)
	}
	return restartCode(rs)
}

func restartCode(rs restartOutcome) int {
	if rs.state == "failed" {
		return 1
	}
	return 0
}

func orEmpty(r io.Reader) io.Reader {
	if r == nil {
		return strings.NewReader("")
	}
	return r
}

func parseImport(r io.Reader) ([][2]string, error) {
	var pairs [][2]string
	sc := bufio.NewScanner(io.LimitReader(r, 1<<20))
	sc.Buffer(make([]byte, 64*1024), 64*1024)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimRight(sc.Text(), "\r")
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		name, value, ok := strings.Cut(text, "=")
		name = strings.TrimSpace(name)
		if !ok {
			return nil, fmt.Errorf("stdin line %d: want name=value", line)
		}
		value, err := unquoteValue(value)
		if err != nil {
			return nil, fmt.Errorf("stdin line %d: %s: %v", line, name, err)
		}
		if _, err := secretname.Normalize(name); err != nil {
			return nil, fmt.Errorf("stdin line %d: %q: %v", line, name, err)
		}
		if value == "" {
			return nil, fmt.Errorf("stdin line %d: %s has an empty value", line, name)
		}
		pairs = append(pairs, [2]string{name, value})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(pairs) == 0 {
		return nil, errors.New("no name=value lines on stdin")
	}
	return pairs, nil
}

func (d deps) terminal(w io.Writer) bool {
	if d.isTerminal != nil {
		return d.isTerminal(w)
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
