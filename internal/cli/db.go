package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const dbUsage = "shipelle: usage: shipelle db list | create <db> | delete <db> [--confirm <db>] | attach <db> -a <app> [--role schema_admin|writer|reader] | detach <db> -a <app> | users list|add|set-role|remove <db> ... | backup list <db> | connect <db> [-- psql args]  [--env NAME] [--json]"

const usersUsage = `shipelle: usage: shipelle db users list <db> [--env NAME] [--json]
shipelle: usage: shipelle db users add <db> <person@domain|app> [--role schema_admin|writer|reader] [--env NAME] [--json]
shipelle: usage: shipelle db users set-role <db> <person@domain|app> <schema_admin|writer|reader> [--env NAME] [--json]
shipelle: usage: shipelle db users remove <db> <person@domain|app> [--env NAME] [--json]`

var roles = map[string]bool{"schema_admin": true, "writer": true, "reader": true}

var databaseName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,38}[a-z0-9]$`)

func checkDatabase(db string) error {
	if !databaseName.MatchString(db) || strings.Contains(db, "__") || db == "postgres" || strings.HasPrefix(db, "template") || strings.HasPrefix(db, "azure") {
		return errors.New("database name must be lowercase letters, digits and underscores, starting with a letter, 2-40 long, and not postgres, template* or azure*")
	}
	return nil
}

func db(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, dbUsage)
		return 2
	}
	switch args[0] {
	case "list":
		return dbList(d, args[1:], stdout, stderr)
	case "create":
		return dbCreate(d, args[1:], stdout, stderr)
	case "delete":
		return dbDelete(d, args[1:], stdout, stderr)
	case "attach", "detach":
		return dbAttach(d, args[0], args[1:], stdout, stderr)
	case "users":
		return dbUsers(d, args[1:], stdout, stderr)
	case "backup":
		return dbBackup(d, args[1:], stdout, stderr)
	case "connect":
		return dbConnect(d, args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, dbUsage)
	return 2
}

func dbList(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("db list", args, nil)
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle db list [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	count, dbs, err := c.Databases(ctx)
	if err != nil {
		return readFail(stderr, err)
	}
	if *asJSON {
		printJSON(stdout, dbs)
		return 0
	}
	switch {
	case count == 0:
		fmt.Fprintf(stdout, "no Postgres server in env %s\n", label)
		return 0
	case len(dbs) == 0:
		fmt.Fprintf(stdout, "no app databases in env %s\n", label)
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVER\tDATABASE\tCHARSET")
	for _, x := range dbs {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", x.Server, x.Name, orDash(x.Charset))
	}
	_ = tw.Flush()
	return 0
}

func dbFail(stderr io.Writer, verb, db, label string, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve db %s yet: it needs a newer shipelle server release\n", label, verb)
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: db %s %s: %v\n", verb, db, err)
	return 1
}

func dbCreate(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("db create", args, nil)
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle db create <db> [--env NAME] [--json]")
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
	res, err := c.CreateDatabase(ctx, name)
	if err != nil {
		return dbFail(stderr, "create", name, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	if created, _ := res["created"].(bool); created {
		fmt.Fprintf(stdout, "created database %s on %v in env %s\n", name, res["server"], label)
	} else {
		fmt.Fprintf(stdout, "database %s already exists on %v in env %s\n", name, res["server"], label)
	}
	fmt.Fprintf(stdout, "next: shipelle db attach %s -a <app>\n", name)
	return 0
}

func dbAttach(d deps, verb string, args []string, stdout, stderr io.Writer) int {
	var app, role string
	fs, envName, asJSON, err := readFlags("db "+verb, args, func(fs *flag.FlagSet) {
		fs.StringVar(&app, "a", "", "the app")
		fs.StringVar(&app, "app", "", "the app")
		if verb == "attach" {
			fs.StringVar(&role, "role", "writer", "the app's role: schema_admin, writer or reader")
		}
	})
	usage := "shipelle: usage: shipelle db detach <db> -a <app> [--env NAME] [--json]"
	if verb == "attach" {
		usage = "shipelle: usage: shipelle db attach <db> -a <app> [--role schema_admin|writer|reader] [--env NAME] [--json]"
	}
	if err != nil || fs.NArg() != 1 || app == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	name := fs.Arg(0)
	if err := checkDatabase(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if role != "" && !roles[role] {
		fmt.Fprintln(stderr, "shipelle: --role must be schema_admin, writer or reader")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var res client.DatabaseResult
	if verb == "attach" {
		res, err = c.AttachDatabase(ctx, name, app, role)
	} else {
		res, err = c.DetachDatabase(ctx, name, app)
	}
	if err != nil {
		return dbFail(stderr, verb, name, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	if verb == "attach" {
		var vars []string
		if vs, ok := res["vars"].([]any); ok {
			for _, v := range vs {
				vars = append(vars, fmt.Sprint(v))
			}
		}
		fmt.Fprintf(stdout, "attached database %s to app %s in env %s as %v, signing in with the app's managed identity (no password)\n", name, app, label, res["role"])
		fmt.Fprintf(stdout, "set %s; new revision %v\n", strings.Join(vars, ", "), res["revision"])
		return 0
	}
	fmt.Fprintf(stdout, "detached database %s from app %s in env %s; its database variables are removed in new revision %v\n", name, app, label, res["revision"])
	return 0
}

func checkWho(who string) error {
	if strings.Contains(who, "@") {
		local, domain, _ := strings.Cut(who, "@")
		if local == "" || domain == "" || strings.ContainsAny(who, " /") {
			return errors.New("a person is named by their sign-in address, as someone@example.com")
		}
		return nil
	}
	if err := secretname.CheckApp(who); err != nil {
		return fmt.Errorf("who must be a person's sign-in address or an app name: %w", err)
	}
	return nil
}

func dbUsers(d deps, args []string, stdout, stderr io.Writer) int {
	sub := ""
	if len(args) > 0 && args[0] != describeArg {
		sub, args = args[0], args[1:]
	}
	var role string
	fs, envName, asJSON, err := readFlags("db users", args, func(fs *flag.FlagSet) {
		if sub == "add" || describing(args) {
			fs.StringVar(&role, "role", "writer", "the role: schema_admin, writer or reader")
		}
	})
	want := map[string]int{"list": 1, "add": 2, "set-role": 3, "remove": 2}[sub]
	if err != nil || want == 0 || fs.NArg() != want {
		fmt.Fprintln(stderr, usersUsage)
		return 2
	}
	name := fs.Arg(0)
	if err := checkDatabase(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	who := ""
	if want > 1 {
		who = strings.ToLower(fs.Arg(1))
		if err := checkWho(who); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	if sub == "set-role" {
		role = fs.Arg(2)
	}
	if sub != "list" && sub != "remove" && !roles[role] {
		fmt.Fprintln(stderr, "shipelle: the role must be schema_admin, writer or reader")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if sub == "list" {
		users, err := c.DatabaseUsers(ctx, name)
		if err != nil {
			return dbFail(stderr, "users list", name, label, err)
		}
		if *asJSON {
			printJSON(stdout, users)
			return 0
		}
		if len(users) == 0 {
			fmt.Fprintf(stdout, "nobody has a role on database %s in env %s\n", name, label)
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "WHO\tROLE\tKIND\tATTACHED")
		for _, u := range users {
			attached := "-"
			if u.Attached {
				attached = "yes"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", u.Name, u.Role, u.Kind, attached)
		}
		_ = tw.Flush()
		return 0
	}
	var res client.DatabaseResult
	switch sub {
	case "add":
		res, err = c.AddDatabaseUser(ctx, name, who, role)
	case "set-role":
		res, err = c.SetDatabaseUserRole(ctx, name, who, role)
	default:
		res, err = c.RemoveDatabaseUser(ctx, name, who)
	}
	if err != nil {
		return dbFail(stderr, "users "+sub, name, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	switch sub {
	case "add":
		fmt.Fprintf(stdout, "%s is %s on database %s in env %s, signing in with their Entra identity (no password)\n", who, role, name, label)
	case "set-role":
		fmt.Fprintf(stdout, "%s is now %s on database %s in env %s (was %v)\n", who, role, name, label, res["previous"])
	default:
		fmt.Fprintf(stdout, "%s has no role on database %s in env %s any more (was %v)\n", who, name, label, res["previous"])
	}
	return 0
}
