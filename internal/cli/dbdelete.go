package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/client"
)

func whoUses(w io.Writer, name string, res client.DatabaseDeletion) {
	users := make([]string, 0, len(res.Users))
	for _, u := range res.Users {
		users = append(users, u.Name+" ("+u.Role+")")
	}
	total := 0
	open := make([]string, 0, len(res.Connections))
	for _, c := range res.Connections {
		total += c.Count
		open = append(open, fmt.Sprintf("%s (%d)", c.Name, c.Count))
	}
	if len(users) > 0 {
		fmt.Fprintf(w, "%d user(s) with a role on database %s, who lose it: %s\n", len(users), name, strings.Join(users, ", "))
	}
	if total > 0 {
		fmt.Fprintf(w, "%d open connection(s) to database %s, which are ended: %s\n", total, name, strings.Join(open, ", "))
	}
}

func dbDelete(d deps, args []string, stdout, stderr io.Writer) int {
	var confirm *string
	fs, envName, asJSON, err := readFlags("db delete", args, func(fs *flag.FlagSet) {
		confirm = fs.String("confirm", "", "the database's name, to confirm without a prompt")
	})
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle db delete <db> [--confirm <db>] [--env NAME] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if err := checkDatabase(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	typed := *confirm
	if typed == "" && !d.promptable() {
		fmt.Fprintf(stderr, "shipelle: delete needs the database's name: shipelle db delete %s --confirm %s\n", name, name)
		return 2
	}
	if typed != "" && !nameConfirmed(stderr, typed, name) {
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	if typed == "" {
		ask, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		use, err := c.DatabaseDeletion(ask, name)
		cancel()
		if err != nil {
			return dbFail(stderr, "delete", name, label, err)
		}
		whoUses(stderr, name, use)
		fmt.Fprintf(stderr, "shipelle cannot bring the database back. Azure can only restore the whole server to an earlier time, while its backups last: shipelle db backup list %s shows these times.\n", name)
		fmt.Fprintf(stderr, "Delete database %s and all its data, in env %s? Type the database's name to confirm: ", name, label)
		line, _ := bufio.NewReader(orEmpty(d.stdin)).ReadString('\n')
		typed = strings.TrimSpace(line)
		if !nameConfirmed(stderr, typed, name) {
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := c.DeleteDatabase(ctx, name, typed)
	if err != nil {
		return dbFail(stderr, "delete", name, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
	} else {
		fmt.Fprintf(stdout, "deleted database %s on %s in env %s\n", name, res.Server, label)
	}
	if res.RolesLeft != "" {
		fmt.Fprintf(stderr, "shipelle: the database is deleted, but Postgres kept roles of it: %s. An Entra administrator of the server removes them with DROP ROLE in the database postgres, before a database of this name is created again\n", res.RolesLeft)
		return 1
	}
	return 0
}
