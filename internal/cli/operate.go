package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

func reportAction(stdout, stderr io.Writer, asJSON bool, label, app, verb string, res client.Result, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: app %s not found in env %s\n", app, label)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 1
	}
	if asJSON {
		res["env"] = label
		printJSON(stdout, res)
		return 0
	}
	line := verb + " " + app
	if s, _ := res["state"].(string); s == "accepted" {
		line += " (accepted: still in progress in Azure; shipelle status " + app + " shows when it finishes)"
	}
	if r, _ := res["recovered"].(bool); r {
		line += " (its failed provisioning was cleared first by re-applying its scale)"
	}
	fmt.Fprintln(stdout, line)
	return 0
}

func scaleApp(d deps, args []string, stdout, stderr io.Writer) int {
	var min, max *int
	fs, envName, asJSON, err := readFlags("scale", args, func(fs *flag.FlagSet) {
		min = fs.Int("min", -1, "minimum replicas (0 scales to zero)")
		max = fs.Int("max", -1, "maximum replicas")
	})
	if err != nil || fs.NArg() != 1 || *min < 0 || *max < 1 || *min > *max {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle scale <app> --min N --max M [--env NAME] [--json]   (0 <= min <= max, max >= 1)")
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
	res, err := c.Scale(context.Background(), app, *min, *max)
	return reportAction(stdout, stderr, *asJSON, label, app, fmt.Sprintf("scaled to %d-%d:", *min, *max), res, err)
}

func appAction(action, verb string) func(deps, []string, io.Writer, io.Writer) int {
	return func(d deps, args []string, stdout, stderr io.Writer) int {
		fs, envName, asJSON, err := readFlags(action, args, nil)
		if err != nil || fs.NArg() != 1 {
			fmt.Fprintf(stderr, "shipelle: usage: shipelle %s <app> [--env NAME] [--json]\n", action)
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
		res, err := c.Action(ctx, app, action)
		return reportAction(stdout, stderr, *asJSON, label, app, verb, res, err)
	}
}

func destroyApp(d deps, args []string, stdout, stderr io.Writer) int {
	var confirm *string
	fs, envName, asJSON, err := readFlags("destroy", args, func(fs *flag.FlagSet) {
		confirm = fs.String("confirm", "", "the app's name, to confirm without a prompt")
	})
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle destroy <app> [--confirm <app>] [--env NAME] [--json]")
		return 2
	}
	app := fs.Arg(0)
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	typed := *confirm
	if typed == "" && !d.promptable() {
		fmt.Fprintf(stderr, "shipelle: destroy needs the app's name: shipelle destroy %s --confirm %s\n", app, app)
		return 2
	}
	if typed != "" && !nameConfirmed(stderr, typed, app) {
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	if typed == "" {
		fmt.Fprintf(stderr, "Destroy %s in env %s? Type the app's name to confirm: ", app, label)
		line, _ := bufio.NewReader(orEmpty(d.stdin)).ReadString('\n')
		typed = strings.TrimSpace(line)
		if !nameConfirmed(stderr, typed, app) {
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := c.Destroy(ctx, app, typed)
	code = reportAction(stdout, stderr, *asJSON, label, app, "destroyed", res, err)
	if code != 0 || *asJSON {
		return code
	}
	if s, _ := res["state"].(string); s == "gone" {
		fmt.Fprintf(stdout, "the app was already gone in env %s; its leftover secrets are removed\n", label)
	}
	var names []string
	if list, ok := res["secretsRemoved"].([]any); ok {
		for _, n := range list {
			if s, ok := n.(string); ok {
				names = append(names, s)
			}
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(stdout, "removed %d secret(s) of %s: %s\n", len(names), app, strings.Join(names, ", "))
	}
	if repo, _ := res["repositoryRemoved"].(string); repo != "" {
		fmt.Fprintf(stdout, "removed the registry repository %s\n", repo)
	}
	if repo, _ := res["repositoryKept"].(string); repo != "" {
		fmt.Fprintf(stdout, "kept the registry repository %s, because %v: someone without a limit removes it with shipelle destroy %s\n", repo, res["repositoryKeptReason"], app)
	}
	if list, ok := res["sandboxRemoved"].([]any); ok && len(list) > 0 {
		fmt.Fprintf(stdout, "removed the sandbox of %s and the disk images made for it\n", app)
	}
	if list, ok := res["schedulesRemoved"].([]any); ok && len(list) > 0 {
		fmt.Fprintf(stdout, "removed %d schedule(s) of %s\n", len(list), app)
	}
	var vols []string
	if list, ok := res["volumesRemoved"].([]any); ok {
		for _, n := range list {
			if s, ok := n.(string); ok {
				vols = append(vols, s)
			}
		}
	}
	if len(vols) > 0 {
		fmt.Fprintf(stdout, "removed %d volume(s) of %s and their data: %s\n", len(vols), app, strings.Join(vols, ", "))
	}
	return 0
}

func nameConfirmed(stderr io.Writer, typed, want string) bool {
	if typed == want {
		return true
	}
	fmt.Fprintf(stderr, "shipelle: %q does not match %s: nothing destroyed\n", typed, want)
	return false
}

func (d deps) promptable() bool {
	if d.stdinTerminal != nil {
		return d.stdinTerminal()
	}
	return stdinIsTerminal(d.stdin)
}
