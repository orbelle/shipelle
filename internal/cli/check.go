package cli

import (
	"context"
	"fmt"
	"io"
	"time"
)

func checkCmd(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("check", args, nil)
	if err != nil || fs.NArg() != 1 || fs.Arg(0) != "login" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle check login [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := c.CheckLogin(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: login check in env %s failed: %v\n", label, err)
		return 1
	}
	res["env"] = label
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	issuer, _ := res["issuer"].(string)
	client, _ := res["client"].(string)
	dashboard, _ := res["dashboard"].(string)
	fmt.Fprintf(stdout, "login: Clerk sign-in at %s is ready for env %s: discovery, signing keys and userinfo answer, the CLI client %s starts a device sign-in, dashboard %s (nobody was signed in)\n", issuer, label, client, dashboard)
	return 0
}
