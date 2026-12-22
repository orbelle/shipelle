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

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	volumesUsage    = "shipelle: usage: shipelle volumes create <name> -a <app> [--size <GB>] | list -a <app> | destroy <name> -a <app> [--confirm <name>]  [--env NAME] [--json]"
	defaultVolumeGB = 1
	maxVolumeGB     = 100
)

func volumesCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, volumesUsage)
		return 2
	}
	switch args[0] {
	case "create":
		return volumeCreate(d, args[1:], stdout, stderr)
	case "list", "ls":
		return volumeList(d, args[1:], stdout, stderr)
	case "destroy":
		return volumeDestroy(d, args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, volumesUsage)
	return 2
}

func appFlag(app *string) func(*flag.FlagSet) {
	return func(fs *flag.FlagSet) {
		fs.StringVar(app, "a", "", "the app")
		fs.StringVar(app, "app", "", "the app")
	}
}

func checkVolumeArgs(stderr io.Writer, app, name string) int {
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if name == "" {
		return 0
	}
	if err := appconfig.CheckVolume(name); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	return 0
}

func volumeFail(stderr io.Writer, verb, name, app, label string, err error) int {
	if errors.Is(err, client.ErrNotFound) {
		if verb == "destroy" {
			fmt.Fprintf(stderr, "shipelle: volume %s of app %s not found in env %s (or the shipelle server does not serve volumes yet: it needs a newer shipelle server release)\n", name, app, label)
			return 1
		}
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve volumes yet: it needs a newer shipelle server release\n", label)
		return 1
	}
	fmt.Fprintf(stderr, "shipelle: volumes %s: %v\n", verb, err)
	return 1
}

func volumeCreate(d deps, args []string, stdout, stderr io.Writer) int {
	var app string
	var size int
	fs, envName, asJSON, err := readFlags("volumes create", args, func(fs *flag.FlagSet) {
		appFlag(&app)(fs)
		fs.IntVar(&size, "size", defaultVolumeGB, "the volume's size in GB, 1 to 100")
	})
	if err != nil || fs.NArg() != 1 || app == "" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle volumes create <name> -a <app> [--size <GB>] [--env NAME] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if code := checkVolumeArgs(stderr, app, name); code != 0 {
		return code
	}
	if size < 1 || size > maxVolumeGB {
		fmt.Fprintf(stderr, "shipelle: --size must be 1 to %d GB\n", maxVolumeGB)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := c.CreateVolume(ctx, app, name, size)
	if err != nil {
		return volumeFail(stderr, "create", name, app, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	fmt.Fprintf(stdout, "created volume %s (%v GB) for app %s in env %s\n", name, res["sizeGB"], app, label)
	fmt.Fprintf(stdout, "next: add to deploy/app.toml\n\n[[mounts]]\nsource = %q\ndestination = \"/data\"\n\nthen shipelle deploy\n", name)
	return 0
}

func volumeList(d deps, args []string, stdout, stderr io.Writer) int {
	var app string
	fs, envName, asJSON, err := readFlags("volumes list", args, appFlag(&app))
	if err != nil || fs.NArg() != 0 || app == "" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle volumes list -a <app> [--env NAME] [--json]")
		return 2
	}
	if code := checkVolumeArgs(stderr, app, ""); code != 0 {
		return code
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	vols, err := c.Volumes(ctx, app)
	if err != nil {
		return volumeFail(stderr, "list", "", app, label, err)
	}
	if *asJSON {
		printJSON(stdout, vols)
		return 0
	}
	if len(vols) == 0 {
		fmt.Fprintf(stdout, "no volumes for app %s in env %s\n", app, label)
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSIZE\tMOUNTED AT\tSTATE")
	for _, v := range vols {
		st := "ready"
		if !v.Registered {
			st = "unregistered"
		}
		fmt.Fprintf(tw, "%s\t%dGB\t%s\t%s\n", v.Name, v.SizeGB, orDash(v.MountedAt), st)
	}
	_ = tw.Flush()
	return 0
}

func volumeDestroy(d deps, args []string, stdout, stderr io.Writer) int {
	var app, confirm string
	fs, envName, asJSON, err := readFlags("volumes destroy", args, func(fs *flag.FlagSet) {
		appFlag(&app)(fs)
		fs.StringVar(&confirm, "confirm", "", "the volume's name, to confirm without a prompt")
	})
	if err != nil || fs.NArg() != 1 || app == "" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle volumes destroy <name> -a <app> [--confirm <name>] [--env NAME] [--json]")
		return 2
	}
	name := fs.Arg(0)
	if code := checkVolumeArgs(stderr, app, name); code != 0 {
		return code
	}
	typed := confirm
	if typed == "" && !d.promptable() {
		fmt.Fprintf(stderr, "shipelle: destroy needs the volume's name: shipelle volumes destroy %s -a %s --confirm %s\n", name, app, name)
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
		fmt.Fprintf(stderr, "Destroy volume %s of app %s in env %s, and its data? Type the volume's name to confirm: ", name, app, label)
		line, _ := bufio.NewReader(orEmpty(d.stdin)).ReadString('\n')
		typed = strings.TrimSpace(line)
		if !nameConfirmed(stderr, typed, name) {
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := c.DestroyVolume(ctx, app, name, typed)
	if err != nil {
		return volumeFail(stderr, "destroy", name, app, label, err)
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	fmt.Fprintf(stdout, "destroyed volume %s of app %s in env %s\n", name, app, label)
	return 0
}
