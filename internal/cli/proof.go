package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

const proofWait = 2 * time.Minute

func proveApp(d deps, args []string, stdout, stderr io.Writer) int {
	var digest *string
	fs, envName, asJSON, err := readFlags("prove", args, func(fs *flag.FlagSet) {
		digest = fs.String("digest", "", "the image digest that the app must run, sha256:... (default: whichever it runs)")
	})
	if err != nil || fs.NArg() != 2 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle prove <app> <guarded environment> [--digest sha256:...] [--env NAME] [--json]")
		return 2
	}
	app, guarded := fs.Arg(0), fs.Arg(1)
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), proofWait)
	defer cancel()
	p, err := c.Prove(ctx, app, guarded, *digest)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: prove %s: env %s has no such app, or its shipelle server is too old for shipelle prove\n", app, label)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: prove %s: %v\n", app, err)
		return 1
	}
	if *asJSON {
		printJSON(stdout, p)
		return 0
	}
	fmt.Fprintln(stdout, p.Proof)
	fmt.Fprintf(stderr, "shipelle: %s runs %s healthy in env %s as revision %s. The proof is for env %s, until %s.\n", app, p.Digest, label, p.Revision, p.For, p.Ends)
	return 0
}

func proofKeyCmd(d deps, args []string, stdout, stderr io.Writer) int {
	name, run := "proof-key", client.Client.ProofKey
	if len(args) > 0 && args[0] == "replace" {
		name, run, args = "proof-key replace", client.Client.ReplaceProofKey, args[1:]
	}
	fs, envName, asJSON, err := readFlags(name, args, func(*flag.FlagSet) {})
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle proof-key [--env NAME] [--json]")
		fmt.Fprintln(stderr, "  shipelle proof-key replace [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), proofWait)
	defer cancel()
	k, err := run(c, ctx)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve %s yet: it needs a newer shipelle server release\n", label, name)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: %s: %v\n", name, err)
		return 1
	}
	if *asJSON {
		printJSON(stdout, k)
		return 0
	}
	fmt.Fprintln(stdout, k.PublicKey)
	return 0
}
