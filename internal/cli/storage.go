package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const storageUsage = "shipelle: usage: shipelle storage create [<bucket>] -a <app> | list | destroy <bucket> [--confirm <bucket>]  [--env NAME] [--json]"

func storageCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, storageUsage)
		return 2
	}
	switch args[0] {
	case "create":
		return storageCreate(d, args[1:], stdout, stderr)
	case "list":
		return storageList(d, args[1:], stdout, stderr)
	case "destroy":
		return storageDestroy(d, args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, storageUsage)
	return 2
}

func checkBucketName(name string) error {
	if err := secretname.CheckApp(name); err != nil {
		return fmt.Errorf("bucket name: %w", err)
	}
	return nil
}

func storageFail(stderr io.Writer, verb, label string, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve storage %s yet: it needs a newer shipelle server release\n", label, verb)
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: storage %s: %v\n", verb, err)
	return 1
}

func storageCreate(d deps, args []string, stdout, stderr io.Writer) int {
	var app string
	fs, envName, asJSON, err := readFlags("storage create", args, func(fs *flag.FlagSet) {
		fs.StringVar(&app, "a", "", "the app that gets the bucket's access as secrets")
		fs.StringVar(&app, "app", "", "the app that gets the bucket's access as secrets")
	})
	if err != nil || fs.NArg() > 1 || app == "" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle storage create [<bucket>] -a <app> [--env NAME] [--json]")
		return 2
	}
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	name := app
	if fs.NArg() == 1 {
		name = fs.Arg(0)
	}
	if err := checkBucketName(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := c.CreateStorage(ctx, name, app)
	if err != nil {
		return storageFail(stderr, "create", label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	verb := "created"
	if created, _ := res["created"].(bool); !created {
		verb = "renewed the access to"
	}
	fmt.Fprintf(stdout, "%s bucket %s for app %s in env %s (storage account %v)\n", verb, name, app, label, res["account"])
	fmt.Fprintf(stdout, "set %s as secrets of %s; new revision %v\n", strings.Join(stringList(res["vars"]), ", "), app, res["revision"])
	fmt.Fprintln(stdout, "the app reads and writes $AZURE_STORAGE_BLOB_ENDPOINT$BUCKET_NAME/<blob>?$AZURE_STORAGE_SAS_TOKEN (the Azure Blob API); shipelle never prints the token")
	return 0
}

func stringList(v any) []string {
	var out []string
	if list, ok := v.([]any); ok {
		for _, x := range list {
			out = append(out, fmt.Sprint(x))
		}
	}
	return out
}

func storageList(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("storage list", args, nil)
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle storage list [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	list, err := c.Storage(ctx)
	if err != nil {
		return storageFail(stderr, "list", label, err)
	}
	if *asJSON {
		printJSON(stdout, list.Buckets)
		return 0
	}
	if len(list.Buckets) == 0 {
		fmt.Fprintf(stdout, "no buckets in env %s\n", label)
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BUCKET\tAPP\tCREATED\tCREATED BY\tKEY VALID UNTIL\tRENEWAL")
	for _, b := range list.Buckets {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", b.Name, orDash(b.App), orDash(b.Created), orDash(b.CreatedBy), orDash(strings.Join(b.Keys, ", ")), orDash(b.Renewal))
	}
	_ = tw.Flush()
	return 0
}

func storageDestroy(d deps, args []string, stdout, stderr io.Writer) int {
	var confirm *string
	fs, envName, asJSON, err := readFlags("storage destroy", args, func(fs *flag.FlagSet) {
		confirm = fs.String("confirm", "", "the bucket's name, to confirm without a prompt")
	})
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle storage destroy <bucket> [--confirm <bucket>] [--env NAME] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if err := checkBucketName(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	typed := *confirm
	if typed == "" && !d.promptable() {
		fmt.Fprintf(stderr, "shipelle: destroy needs the bucket's name: shipelle storage destroy %s --confirm %s\n", name, name)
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
		fmt.Fprintf(stderr, "Destroy bucket %s and every object in it, in env %s? Type the bucket's name to confirm: ", name, label)
		line, _ := bufio.NewReader(orEmpty(d.stdin)).ReadString('\n')
		typed = strings.TrimSpace(line)
		if !nameConfirmed(stderr, typed, name) {
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := c.DestroyStorage(ctx, name)
	if err != nil {
		return storageFail(stderr, "destroy", label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	fmt.Fprintf(stdout, "destroyed bucket %s in env %s; its access key is revoked\n", name, label)
	if removed := stringList(res["secretsRemoved"]); len(removed) > 0 {
		fmt.Fprintf(stdout, "removed %s from app %v; new revision %v\n", strings.Join(removed, ", "), res["app"], res["revision"])
	}
	return 0
}
