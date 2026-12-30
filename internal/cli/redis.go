package cli

import (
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

func redisCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "attach" && args[0] != "detach" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle redis attach|detach -a <app> [--env NAME] [--json]")
		return 2
	}
	verb := args[0]
	var app string
	fs, envName, asJSON, err := readFlags("redis "+verb, args[1:], func(fs *flag.FlagSet) {
		fs.StringVar(&app, "a", "", "the app")
		fs.StringVar(&app, "app", "", "the app")
	})
	if err != nil || fs.NArg() != 0 || app == "" {
		fmt.Fprintf(stderr, "shipelle: usage: shipelle redis %s -a <app> [--env NAME] [--json]\n", verb)
		return 2
	}
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	call := c.AttachRedis
	if verb == "detach" {
		call = c.DetachRedis
	}
	res, err := call(ctx, app)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve redis %s yet: it needs a newer shipelle server release\n", label, verb)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: redis %s: %v\n", verb, err)
		return 1
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	if verb == "attach" {
		fmt.Fprintf(stdout, "attached app %s to the Redis of env %s with a credential of its own, for keys that start with %v\n", app, label, res["keyPrefix"])
		fmt.Fprintf(stdout, "set %s as secrets of %s; new revision %v\n", strings.Join(stringList(res["vars"]), ", "), app, res["revision"])
		return 0
	}
	fmt.Fprintf(stdout, "detached app %s from the Redis of env %s; its credential no longer works; new revision %v\n", app, label, res["revision"])
	return 0
}
