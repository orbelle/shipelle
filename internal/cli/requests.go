package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/orbelle/shipelle/internal/client"
)

const (
	maxProofFile  = 16 * 1024
	nothingYet    = "Nothing is deployed yet."
	notApprovable = "Guarded environments are not finished, and nothing can approve a request yet."
)

func readProof(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxProofFile+1))
	if err != nil {
		return "", err
	}
	proof := strings.TrimSpace(string(b))
	if proof == "" || len(b) > maxProofFile {
		return "", errors.New(name + " holds no health proof: shipelle prove <app> <guarded environment> prints one")
	}
	return proof, nil
}

func (d deps) withKeptSignIn() deps {
	getenv := d.getenvOr()
	d.seen = nil
	d.getenv = func(name string) string {
		switch name {
		case APITokenEnv, "SHIPELLE_TOKEN", ServerURLEnv:
			return ""
		}
		return getenv(name)
	}
	return d
}

func deployOrAsk(ctx context.Context, d deps, c client.Client, label, app, config, tag, source, proof string) (client.DeployResult, error) {
	if proof != "" {
		return c.DeployProved(ctx, app, config, tag, source, proof)
	}
	res, err := c.DeployFrom(ctx, app, config, tag, source)
	var guarded *client.GuardedError
	if !errors.As(err, &guarded) || guarded.Digest == "" {
		return res, err
	}
	noProof := func(err error) (client.DeployResult, error) {
		return res, fmt.Errorf("the environment is guarded, and there is no proof from env %s that %s is healthy there: %w. Or give --proof with a file that shipelle prove wrote. No request is made", guarded.Before, guarded.Digest, err)
	}
	before, _, err := secretsClient(d.withKeptSignIn(), guarded.Before)
	if err != nil {
		return noProof(err)
	}
	wait, cancel := context.WithTimeout(ctx, proofWait)
	defer cancel()
	p, err := before.Prove(wait, app, label, guarded.Digest)
	if errors.Is(err, client.ErrNotFound) {
		err = errors.New("it has no app " + app + ", or its shipelle server is too old for shipelle prove")
	}
	if err != nil {
		return noProof(err)
	}
	return c.DeployProved(ctx, app, config, tag, source, p.Proof)
}

func printAsked(stdout io.Writer, label string, q client.DeployRequest, asJSON bool) int {
	if asJSON {
		printJSON(stdout, map[string]any{"env": label, "app": q.App, "image": q.Image, "request": q.ID, "digest": q.Digest, "ends": q.Ends, "deployed": false, "note": nothingYet + " " + notApprovable})
		return 0
	}
	fmt.Fprintf(stdout, "asked for a deploy of %s to %s in env %s, which is guarded\nrequest  %s\ndigest   %s\nends     %s\n%s %s shipelle requests %s --env %s shows it.\n", q.Image, q.App, label, q.ID, q.Digest, q.Ends.Format(time.RFC3339), nothingYet, notApprovable, q.ID, label)
	return 0
}

func askedBy(q client.DeployRequest) string {
	if q.Token != "" {
		return q.By + " (token " + q.Token + ")"
	}
	return q.By
}

func requestsCmd(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("requests", args, func(*flag.FlagSet) {})
	if err != nil || fs.NArg() > 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle requests [ID] [--env NAME] [--json]")
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if fs.NArg() == 1 {
		return showRequest(ctx, c, label, fs.Arg(0), *asJSON, stdout, stderr)
	}
	list, err := c.Requests(ctx)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve requests yet: it needs a newer shipelle server release\n", label)
		return 1
	}
	if err != nil {
		return readFail(stderr, err)
	}
	if *asJSON {
		printJSON(stdout, list)
		return 0
	}
	if !list.Guarded {
		fmt.Fprintf(stdout, "env %s is not guarded, so a deploy to it makes no request\n", label)
		return 0
	}
	if len(list.Requests) == 0 {
		fmt.Fprintf(stdout, "no request is open in env %s\n", label)
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tAPP\tIMAGE\tDIGEST\tASKED BY\tMADE\tENDS")
	for _, q := range list.Requests {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", q.ID, q.App, q.Image, q.Digest, askedBy(q), q.Made.Format(time.RFC3339), q.Ends.Format(time.RFC3339))
	}
	_ = tw.Flush()
	return 0
}

func showRequest(ctx context.Context, c client.Client, label, id string, asJSON bool, stdout, stderr io.Writer) int {
	got, err := c.Request(ctx, id)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: no request %s is open in env %s: it ended, a newer one took its place, or there was none (shipelle requests lists the open ones)\n", id, label)
		return 1
	}
	if err != nil {
		return readFail(stderr, err)
	}
	if asJSON {
		printJSON(stdout, got)
		return 0
	}
	q := got.Request
	fmt.Fprintf(stdout, "request   %s\napp       %s\nimage     %s\ndigest    %s\nasked by  %s\nmade      %s\nends      %s\n", q.ID, q.App, q.Image, q.Digest, askedBy(q), q.Made.Format(time.RFC3339), q.Ends.Format(time.RFC3339))
	fmt.Fprintf(stdout, "proof     env %s says that its revision %s ran this digest healthy at %s, until %s\n", q.Proof.Env, q.Proof.Revision, q.Proof.Made.Format(time.RFC3339), q.Proof.Ends.Format(time.RFC3339))
	fmt.Fprintf(stdout, "file      deploy/app.toml with the SHA-256 %s\n\n", q.Config)
	switch {
	case got.Changes.From == "":
		fmt.Fprintln(stdout, "The server keeps no deploy/app.toml of a release that serves, so all of it is new:")
	case len(got.Changes.Lines) == 0:
		fmt.Fprintf(stdout, "deploy/app.toml is the same as that of %s, which serves.\n", got.Changes.From)
	default:
		fmt.Fprintf(stdout, "What changes in deploy/app.toml from that of %s, which serves:\n", got.Changes.From)
	}
	for _, l := range got.Changes.Lines {
		fmt.Fprintln(stdout, l)
	}
	return 0
}
