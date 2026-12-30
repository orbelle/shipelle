package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	maxLogTail  = 1000
	maxLogSince = 24 * time.Hour
)

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func printJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func readFlags(name string, args []string, extra func(*flag.FlagSet)) (*flag.FlagSet, *string, *bool, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	envName := envFlag(fs)
	if extra != nil {
		extra(fs)
	}
	fs, asJSON, err := jsonFlags(fs, args)
	return fs, envName, asJSON, err
}

func jsonFlags(fs *flag.FlagSet, args []string) (*flag.FlagSet, *bool, error) {
	asJSON := fs.Bool("json", false, "print JSON")
	if describing(args) {
		if err := parseFlags(fs, []string{describeArg}); err != nil {
			return nil, nil, err
		}
	}
	var positional []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return nil, nil, err
		}
		args = fs.Args()
		if len(args) > 0 {
			positional = append(positional, args[0])
			args = args[1:]
		}
	}
	_ = fs.Parse(positional)
	return fs, asJSON, nil
}

func readFail(stderr io.Writer, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintln(stderr, "shipelle: the shipelle server does not serve this read: it needs a newer shipelle server release")
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: %v\n", err)
	return 1
}

func appFail(stderr io.Writer, app, label string, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: app %s not found in env %s\n", app, label)
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: %v\n", err)
	return 1
}

func listApps(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "create" {
		return createApp(d, args[1:], stdout, stderr)
	}
	fs, envName, asJSON, err := readFlags("apps", args, nil)
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle apps [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := c.Apps(ctx)
	if err != nil {
		return readFail(stderr, err)
	}
	if *asJSON {
		printJSON(stdout, appsJSON(list))
		return 0
	}
	printApps(list, label, stdout)
	printSandboxes(d, list, stdout, stderr)
	return 0
}

func printApps(list client.AppList, label string, stdout io.Writer) {
	type row struct{ name, cells string }
	var rows []row
	for _, a := range list.Apps {
		rows = append(rows, row{a.Name, fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s", appconfig.TypeContainer, orDash(a.Access), yesDash(a.Protected), orDash(a.Image), orDash(a.Revision), a.Health, a.Replicas, urlCell(a.URLs, a.URL, a.Access))})
	}
	for _, b := range list.Sandboxes {
		if b.Name != "" {
			rows = append(rows, row{b.Name, fmt.Sprintf("%s\t-\t-\t%s\t%s\t%s\t-\t-", appconfig.TypeSandbox, orDash(b.Image), orDash(b.Revision), orDash(b.State))})
		}
	}
	if len(rows) == 0 {
		fmt.Fprintf(stdout, "no apps in env %s\n", label)
		return
	}
	slices.SortStableFunc(rows, func(a, b row) int { return strings.Compare(a.name, b.name) })
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tTYPE\tACCESS\tPROTECTED\tIMAGE\tREVISION\tHEALTH\tREPLICAS\tURL")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\n", r.name, r.cells)
	}
	_ = tw.Flush()
}

func showStatus(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("status", args, nil)
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle status <app> [--env NAME] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if err := secretname.CheckApp(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	st, err := c.Status(ctx, name)
	if err != nil {
		return appFail(stderr, name, label, err)
	}
	if st.Sandbox != nil {
		printSandboxStatus(d, st, *asJSON, stdout)
		return 0
	}
	if *asJSON {
		printJSON(stdout, st)
		return 0
	}
	last := "-"
	if !st.LastDeploy.IsZero() {
		last = st.LastDeploy.UTC().Format(time.RFC3339)
	}
	fmt.Fprintf(stdout, "app          %s\naccess       %s\nimage        %s\n", st.Name, orDash(st.Access), orDash(st.Image))
	for _, u := range urlList(st.URLs, st.URL, st.Access) {
		fmt.Fprintf(stdout, "url          %s\n", u)
	}
	if st.Protected {
		fmt.Fprintf(stdout, "protected    yes (%s)\n", orDash(st.ProtectedBy))
	}
	for _, p := range st.Ports {
		fmt.Fprintf(stdout, "port         %d/tcp internal: other shipelle apps dial %s\n", p.Port, p.Address)
	}
	if st.Concurrency > 0 {
		fmt.Fprintf(stdout, "requests     %d at once per replica\n", st.Concurrency)
	}
	fmt.Fprintf(stdout, "identity     %s\nidentities   %s\nlast deploy  %s\n", orDash(st.Identity), orDash(strings.Join(st.Identities, ", ")), last)
	if p := st.Provisioning; p.State != "" {
		line := p.State
		if !p.Since.IsZero() {
			line += " (last change " + p.Since.UTC().Format(time.RFC3339) + ")"
		}
		fmt.Fprintf(stdout, "provisioning %s\n", line)
		if p.Stuck {
			fmt.Fprintf(stdout, "warning      %s\n", p.Note)
		}
	}
	fmt.Fprintln(stdout)
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "REVISION\tACTIVE\tTRAFFIC\tHEALTH\tSTATE\tREPLICAS\tCREATED")
	for _, r := range st.Revisions {
		fmt.Fprintf(tw, "%s\t%t\t%d%%\t%s\t%s\t%d\t%s\n", r.Name, r.Active, r.Traffic, r.Health, orDash(r.State), r.Replicas, r.Created.UTC().Format(time.RFC3339))
	}
	_ = tw.Flush()
	return 0
}

func showLogs(d deps, args []string, stdout, stderr io.Writer) int {
	var since, interval *time.Duration
	var tail *int
	var follow *bool
	fs, envName, asJSON, err := readFlags("logs", args, func(fs *flag.FlagSet) {
		since = fs.Duration("since", time.Hour, "how far back to start")
		tail = fs.Int("tail", 100, "at most this many lines per query")
		follow = fs.Bool("follow", false, "keep polling for new lines until interrupted")
		fs.BoolVar(follow, "f", false, "keep polling for new lines until interrupted")
		interval = fs.Duration("interval", 5*time.Second, "how often --follow polls")
	})
	if err != nil || fs.NArg() != 1 || *tail < 1 || *tail > maxLogTail || *since <= 0 || *since > maxLogSince || *interval < time.Second {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle logs <app> [--env NAME] [--since 1h (up to 24h)] [--tail 100 (up to 1000)] [--follow] [--interval 5s] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if err := secretname.CheckApp(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if _, err := c.Status(ctx, name); err != nil {
		return appFail(stderr, name, label, err)
	}
	wait := d.wait
	if wait == nil {
		wait = sleep
	}
	now := d.now
	if now == nil {
		now = time.Now
	}
	after := now().Add(-*since)
	enc := json.NewEncoder(stdout)
	for {
		lines, err := c.Logs(ctx, name, after, *tail)
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			return readFail(stderr, err)
		}
		for _, l := range lines {
			if *asJSON {
				_ = enc.Encode(l)
			} else {
				fmt.Fprintf(stdout, "%s  %s  %s  %s\n", l.Time.UTC().Format(time.RFC3339Nano), orDash(l.Revision), orDash(l.Stream), l.Line)
			}
			if l.Time.After(after) {
				after = l.Time
			}
		}
		if !*follow || !wait(ctx, *interval) {
			return 0
		}
	}
}

func urlList(urls []string, url, access string) []string {
	if len(urls) == 0 && url != "" && access != "internal" {
		urls = []string{url}
	}
	if len(urls) == 0 {
		if access == "internal" {
			return []string{"internal"}
		}
		return []string{"-"}
	}
	return urls
}

func yesDash(b bool) string {
	if b {
		return "yes"
	}
	return "-"
}

func urlCell(urls []string, url, access string) string {
	return strings.Join(urlList(urls, url, access), " ")
}
