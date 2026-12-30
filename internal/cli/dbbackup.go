package cli

import (
	"context"
	"fmt"
	"io"
	"text/tabwriter"
	"time"
)

func dbBackup(d deps, args []string, stdout, stderr io.Writer) int {
	sub := ""
	if len(args) > 0 && args[0] != describeArg {
		sub, args = args[0], args[1:]
	}
	fs, envName, asJSON, err := readFlags("db backup", args, nil)
	if err != nil || sub != "list" || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle db backup list <db> [--env NAME] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if err := checkDatabase(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := c.DatabaseBackups(ctx, name)
	if err != nil {
		return dbFail(stderr, "backup list", name, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	if res.Earliest.IsZero() {
		fmt.Fprintf(stdout, "database %s in env %s has no time it can be restored to yet\n", name, label)
		return 0
	}
	fmt.Fprintf(stdout, "database %s in env %s can be restored to any time from %s to %s\n", name, label, res.Earliest.UTC().Format(time.RFC3339Nano), res.Latest.UTC().Format(time.RFC3339Nano))
	if len(res.Backups) > 0 {
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "BACKUP\tCOMPLETED\tTYPE")
		for _, b := range res.Backups {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", b.Name, b.Completed.UTC().Format(time.RFC3339Nano), orDash(b.Type))
		}
		_ = tw.Flush()
	}
	fmt.Fprintf(stdout, "the operator restores it in Azure: all of server %s, as a new server\n", res.Server)
	return 0
}
