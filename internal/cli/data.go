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

const dataUsage = "shipelle: usage: shipelle data list | describe <dataset> | attach <dataset> -a <app> [--role reader] | detach <dataset> -a <app>  [--env NAME] [--json]"

var dataSetName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

func checkDataSet(name string) error {
	if !dataSetName.MatchString(name) {
		return errors.New("a data set name is lowercase letters, digits and -, starting with a letter, up to 31 long")
	}
	return nil
}

func dataCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, dataUsage)
		return 2
	}
	switch args[0] {
	case "list":
		return dataList(d, args[1:], stdout, stderr)
	case "describe":
		return dataDescribe(d, args[1:], stdout, stderr)
	case "attach", "detach":
		return dataAttach(d, args[0], args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, dataUsage)
	return 2
}

func dataFail(stderr io.Writer, verb, label string, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve data %s yet: it needs a newer shipelle server release\n", label, verb)
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: data %s: %v\n", verb, err)
	return 1
}

func dataList(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("data list", args, nil)
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle data list [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := c.DataSets(ctx)
	if err != nil {
		return dataFail(stderr, "list", label, err)
	}
	if *asJSON {
		printJSON(stdout, list)
		return 0
	}
	if len(list.Datasets) == 0 {
		fmt.Fprintf(stdout, "the data service %s serves no data set yet in env %s\n", list.Service, label)
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DATASET\tMETHOD\tPATH")
	for _, ds := range list.Datasets {
		if len(ds.Routes) == 0 {
			fmt.Fprintf(tw, "%s\t-\t-\n", ds.Name)
		}
		for _, r := range ds.Routes {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", ds.Name, r.Method, r.Path)
		}
	}
	_ = tw.Flush()
	fmt.Fprintf(stdout, "next: shipelle data describe <dataset>, then shipelle data attach <dataset> -a <app>\n")
	return 0
}

func dataDescribe(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("data describe", args, nil)
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle data describe <dataset> [--env NAME] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if err := checkDataSet(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	page, err := c.DataSet(ctx, name)
	if err != nil {
		return dataFail(stderr, "describe", label, err)
	}
	if *asJSON {
		printJSON(stdout, page)
		return 0
	}
	_, _ = io.WriteString(stdout, page.Markdown)
	if !strings.HasSuffix(page.Markdown, "\n") {
		fmt.Fprintln(stdout)
	}
	return 0
}

func dataAttach(d deps, verb string, args []string, stdout, stderr io.Writer) int {
	var app, role string
	fs, envName, asJSON, err := readFlags("data "+verb, args, func(fs *flag.FlagSet) {
		fs.StringVar(&app, "a", "", "the app")
		fs.StringVar(&app, "app", "", "the app")
		if verb == "attach" {
			fs.StringVar(&role, "role", "reader", "the app's role on the data set: reader (the only role)")
		}
	})
	usage := "shipelle: usage: shipelle data detach <dataset> -a <app> [--env NAME] [--json]"
	if verb == "attach" {
		usage = "shipelle: usage: shipelle data attach <dataset> -a <app> [--role reader] [--env NAME] [--json]"
	}
	if err != nil || fs.NArg() != 1 || app == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	name := fs.Arg(0)
	if err := checkDataSet(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if verb == "attach" && role != "reader" {
		fmt.Fprintln(stderr, "shipelle: --role must be reader, the only data role")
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
		res, err = c.AttachData(ctx, name, app, role)
	} else {
		res, err = c.DetachData(ctx, name, app)
	}
	if err != nil {
		return dataFail(stderr, verb, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	if verb == "attach" {
		if attached, _ := res["attached"].(bool); !attached {
			fmt.Fprintf(stdout, "app %s is already attached to data set %s in env %s as %v; nothing changed\n", app, name, label, res["role"])
			return 0
		}
		fmt.Fprintf(stdout, "attached data set %s to app %s in env %s as %v; the app reads it with its own managed identity (no key)\n", name, app, label, res["role"])
		fmt.Fprintf(stdout, "set DATA_URL, DATA_AUDIENCE; new revision %v\n", res["revision"])
		fmt.Fprintf(stdout, "next: shipelle data describe %s\n", name)
		return 0
	}
	if vars, _ := res["vars"].([]any); len(vars) > 0 {
		fmt.Fprintf(stdout, "detached data set %s from app %s in env %s; DATA_URL stays for its other data sets, new revision %v\n", name, app, label, res["revision"])
		return 0
	}
	fmt.Fprintf(stdout, "detached data set %s from app %s in env %s; DATA_URL and DATA_AUDIENCE are removed in new revision %v\n", name, app, label, res["revision"])
	return 0
}
