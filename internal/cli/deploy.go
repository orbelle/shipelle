package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

var imageTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

const deployPoll = 5 * time.Second

type revisionOutcome struct {
	healthy bool
	health  string
	state   string
	url     string
	reason  string
}

func failedRevision(r client.Revision) bool {
	return strings.EqualFold(r.Health, "Unhealthy") || strings.EqualFold(r.State, "Failed") || strings.EqualFold(r.State, "Degraded")
}

func waitRevision(ctx context.Context, d deps, c client.Client, app, revision string, hold, timeout time.Duration) revisionOutcome {
	wait := d.wait
	if wait == nil {
		wait = sleep
	}
	now := d.now
	if now == nil {
		now = time.Now
	}
	held := now().Add(hold)
	deadline := held.Add(timeout)
	out := revisionOutcome{health: "unknown", reason: "it did not appear"}
	for {
		if st, err := c.Status(ctx, app); err == nil {
			out.url = st.URL
			if len(st.URLs) > 0 {
				out.url = st.URLs[0]
			}
			for _, r := range st.Revisions {
				if r.Name != revision {
					continue
				}
				out.health, out.state = r.Health, r.State
				switch {
				case failedRevision(r):
					out.reason = fmt.Sprintf("it is %s (state %s)", r.Health, orDash(r.State))
					return out
				case strings.EqualFold(r.Health, "Healthy") && !now().Before(held):
					out.healthy = true
					return out
				}
				out.reason = fmt.Sprintf("it is still %s (state %s)", r.Health, orDash(r.State))
			}
		}
		if !now().Before(deadline) || !wait(ctx, deployPoll) {
			out.reason += fmt.Sprintf(" after %s", hold+timeout)
			return out
		}
	}
}

type canary struct {
	share   int
	hold    time.Duration
	timeout time.Duration
	deploy  func(revision string, share int) (client.DeployResult, error)
}

func (cn canary) run(ctx context.Context, d deps, c client.Client, app, revision string, got revisionOutcome, progress io.Writer) (after revisionOutcome, failure, problem string) {
	shared, err := cn.deploy(revision, cn.share)
	if err != nil {
		return got, fmt.Sprintf("revision %s is healthy but could not take %d%% of the traffic: %v", revision, cn.share, err), ""
	}
	fmt.Fprintf(progress, "revision %s is healthy and takes %d%% of the traffic for %s; revision %s takes the rest\n", revision, cn.share, cn.hold, shared.Previous)
	got = waitRevision(ctx, d, c, app, revision, cn.hold, cn.timeout)
	if !got.healthy {
		return got, fmt.Sprintf("revision %s is not healthy with %d%% of the traffic: %s", revision, cn.share, got.reason), ""
	}
	promoted, err := cn.deploy(revision, 0)
	if err != nil {
		return got, "revision " + revision + " is healthy but could not take all traffic: " + err.Error(), ""
	}
	return got, "", promoted.Problem
}

type servingRevision struct {
	revision string
	newer    string
	message  string
}

func rollBack(ctx context.Context, c client.Client, app, label string, res client.DeployResult) (servingRevision, bool) {
	rb, err := c.Rollback(ctx, app, res.Revision)
	deactivated := ""
	if rb.Deactivated {
		deactivated = "; " + res.Revision + " is deactivated"
	}
	switch {
	case err == nil && rb.Newer != "" && rb.Newer != rb.Serving && rb.NewerShare > 0:
		return servingRevision{revision: rb.Serving, newer: rb.Newer, message: fmt.Sprintf("a newer change, revision %s, has %d%% of the traffic, which is left as it is: revision %s serves the rest%s", rb.Newer, rb.NewerShare, rb.Serving, deactivated)}, false
	case err == nil && rb.Newer != "":
		return servingRevision{revision: rb.Serving, newer: rb.Newer, message: "a newer change, revision " + rb.Newer + ", took its place and the traffic is left as it is: revision " + rb.Serving + " serves" + deactivated}, false
	case err == nil:
		return servingRevision{revision: rb.Serving, message: "rolled back: revision " + rb.Serving + " serves all traffic" + deactivated}, true
	case errors.Is(err, client.ErrNothingHealthy):
		return servingRevision{message: "no earlier revision is healthy, so nothing serves " + app}, false
	case errors.Is(err, client.ErrNotFound):
		msg := "the shipelle server in env " + label + " cannot roll back yet: it needs a newer shipelle server release"
		if res.Previous != "" {
			msg += "; the previous revision " + res.Previous + " may still serve"
		}
		return servingRevision{message: msg}, false
	}
	return servingRevision{message: "the roll back failed (" + err.Error() + "); shipelle status " + app + " shows which revision serves"}, false
}

func untilBuilt(d deps, timeout time.Duration, step func(revision string, left time.Duration) (client.DeployResult, error)) (client.DeployResult, error) {
	now := d.now
	if now == nil {
		now = time.Now
	}
	deadline := now().Add(timeout)
	image, revision := "", ""
	for {
		res, err := step(revision, max(deadline.Sub(now()), time.Second))
		if err != nil {
			return res, err
		}
		if image == "" {
			image = res.Image
		}
		if res.State != client.DeployBuilding {
			res.Image = image
			return res, nil
		}
		revision = res.Revision
	}
}

func printGiven(stdout io.Writer, app string, secrets []string) {
	if len(secrets) > 0 {
		fmt.Fprintf(stdout, "%s has the secrets: %s\n", app, strings.Join(secrets, ", "))
	}
}

func deployUsage(stderr io.Writer) int {
	fmt.Fprintln(stderr, "shipelle: usage: shipelle deploy (--image <app>:<tag> | --tag <image tag>) [--dir . | --config <file>] [--env NAME] [--canary PERCENT [--canary-for 5m]] [--no-wait] [--timeout 10m] [--proof FILE] [--json]")
	return 2
}

func deployApp(d deps, args []string, stdout, stderr io.Writer) int {
	var cf *configFile
	var tag, image, proofFile *string
	var noWait *bool
	var timeout, hold *time.Duration
	var share *int
	flags, envName, asJSON, err := readFlags("deploy", args, func(fs *flag.FlagSet) {
		cf = configFlags(fs, "the app repo holding deploy/app.toml")
		tag = fs.String("tag", "", "the image tag to deploy, pushed by the app repo's image pipeline to the environment's registry under the file's image name")
		image = fs.String("image", "", "<app>:<tag> pushed to the registry's apps/<app> (shipelle apps create, shipelle auth docker, docker push)")
		proofFile = fs.String("proof", "", "for a guarded environment: the file with the health proof that shipelle prove printed (default: shipelle gets it from the environment before it, with your sign-in there)")
		noWait = fs.Bool("no-wait", false, "return once the shipelle server has asked Azure, without waiting for the new revision")
		timeout = fs.Duration("timeout", 10*time.Minute, "how long to wait for the new revision to be healthy")
		share = fs.Int("canary", 0, "the percentage of the traffic, 1 to 99, that the new release gets first, once it is healthy")
		hold = fs.Duration("canary-for", 5*time.Minute, "how long the canary must stay healthy before it gets all traffic")
	})
	if err != nil || flags.NArg() != 0 || (*tag == "") == (*image == "") || *timeout <= 0 {
		return deployUsage(stderr)
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["canary"] && (*share < 1 || *share > 99 || *hold <= 0 || *noWait) || given["canary-for"] && !given["canary"] {
		fmt.Fprintln(stderr, "shipelle: --canary is a percentage from 1 to 99, --canary-for is a time above 0 and needs --canary, and --no-wait is not for a canary: shipelle watches it")
		return 2
	}
	source, imageApp, imageRegistry := "", "", ""
	if *image != "" {
		a, t, r, err := parseImageRef(*image)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
		source, imageApp, imageRegistry, *tag = "shipelle", a, r, t
	}
	if !imageTag.MatchString(*tag) {
		fmt.Fprintf(stderr, "shipelle: %q is not an image tag (letters, digits, _ . -, up to 128)\n", *tag)
		return 2
	}
	if cf.both() {
		fmt.Fprintf(stderr, "shipelle: %v\n", errDirAndConfig)
		return 2
	}
	proof := ""
	if given["proof"] {
		if proof, err = readProof(*proofFile); err != nil {
			fmt.Fprintf(stderr, "shipelle: --proof: %v\n", err)
			return 1
		}
	}
	raw, err := cf.read()
	if err != nil {
		reportConfigError(stderr, err)
		return 1
	}
	e, err := d.namedEnvironment(*envName)
	if err != nil {
		return reportOpen(stderr, err)
	}
	cfg, err := appconfig.Parse(string(raw), e.name)
	if err != nil {
		reportConfigFileError(stderr, cf.label(), err)
		return 1
	}
	app := cfg.Name
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	if imageApp != "" && imageApp != app {
		fmt.Fprintf(stderr, "shipelle: --image is for app %s, but %s names app %s\n", imageApp, cf.label(), app)
		return 2
	}
	if cfg.IsSandbox() && *noWait {
		fmt.Fprintf(stderr, "shipelle: --no-wait is not for %s, which has type sandbox: its deploy is finished while shipelle waits\n", app)
		return 2
	}
	if cfg.IsSandbox() && *share > 0 {
		fmt.Fprintf(stderr, "shipelle: --canary is not for %s, which has type sandbox: a sandbox has no traffic to share\n", app)
		return 2
	}
	c, label, code := d.openNamed(e, stderr)
	if code != 0 {
		return code
	}
	ctx := context.Background()
	if imageRegistry != "" {
		e, err := c.Env(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: asking the shipelle server for env %s's registry: %v\n", label, err)
			return 1
		}
		if e.Registry == "" || !strings.EqualFold(imageRegistry, e.Registry) {
			fmt.Fprintf(stderr, "shipelle: %s is not env %s's registry (%s)\n", imageRegistry, label, e.Registry)
			return 2
		}
	}
	var res client.DeployResult
	command := "deploy"
	cn := canary{share: *share, hold: *hold, timeout: *timeout, deploy: func(revision string, share int) (client.DeployResult, error) {
		return c.DeployCanary(ctx, app, string(raw), *tag, source, revision, share)
	}}
	if cn.share > 0 {
		command = "deploy --canary"
		res, err = cn.deploy("", cn.share)
	} else if cfg.IsSandbox() {
		res, err = untilBuilt(d, *timeout, func(revision string, left time.Duration) (client.DeployResult, error) {
			return c.DeploySandbox(ctx, app, string(raw), *tag, source, revision, left)
		})
	} else {
		res, err = deployOrAsk(ctx, d, c, label, app, string(raw), *tag, source, proof)
	}
	var missing *client.MissingSecretsError
	switch {
	case errors.As(err, &missing):
		if *asJSON {
			printJSON(stdout, map[string]any{"env": label, "app": app, "deployed": false, "missing": missing.Missing})
		}
		fmt.Fprintf(stderr, "shipelle: %s declares secrets not set in env %s: %s (shipelle secrets set %s <name>); nothing was deployed\n", cf.label(), label, strings.Join(missing.Missing, ", "), app)
		return 1
	case errors.Is(err, client.ErrNotFound):
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve %s yet: it needs a newer shipelle server release\n", label, command)
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "shipelle: deploy %s: %v\n", app, err)
		return 1
	}
	if res.Request != nil {
		return printAsked(stdout, label, *res.Request, *asJSON)
	}
	out := map[string]any{"env": label, "app": app, "image": res.Image, "revision": res.Revision, "previous": res.Previous, "created": res.Created, "deployed": true, "secrets": res.Secrets}
	if cfg.IsSandbox() {
		if *asJSON {
			out["type"], out["sandbox"], out["group"] = cfg.Type, res.Sandbox, res.Group
			printJSON(stdout, out)
			return 0
		}
		fmt.Fprintf(stdout, "deployed %s to %s in env %s: sandbox %s in group %s is Running as %s, which does not prove that the program in it runs\n", res.Image, app, label, res.Sandbox, res.Group, res.Revision)
		printGiven(stdout, app, res.Secrets)
		return 0
	}
	if *noWait {
		if *asJSON {
			printJSON(stdout, out)
			return 0
		}
		fmt.Fprintf(stdout, "deploying %s to %s in env %s as revision %s: not waiting (shipelle status %s)\n", res.Image, app, label, res.Revision, app)
		printGiven(stdout, app, res.Secrets)
		return 0
	}
	got := waitRevision(ctx, d, c, app, res.Revision, 0, *timeout)
	started, failure, problem := got.healthy, "", ""
	if !started {
		failure = "revision " + res.Revision + " is not healthy: " + got.reason
	}
	if cn.share > 0 && res.State != client.DeployStaged {
		cn.share = 0
		fmt.Fprintf(stderr, "shipelle: no earlier release of %s serves in env %s, so the new one gets all traffic at once\n", app, label)
	}
	if cn.share > 0 && started {
		progress := stdout
		if *asJSON {
			progress = io.Discard
		}
		got, failure, problem = cn.run(ctx, d, c, app, res.Revision, got, progress)
	}
	if *share > 0 {
		out["canary"] = cn.share
	}
	out["healthy"], out["health"], out["url"] = got.healthy, got.health, got.url
	if failure != "" {
		sv, rolledBack := rollBack(ctx, c, app, label, res)
		out["serving"], out["rolledBack"] = sv.revision, rolledBack
		if sv.newer != "" {
			out["newer"] = sv.newer
		}
		if *asJSON {
			printJSON(stdout, out)
		}
		serving := sv.message
		if !started && len(cfg.ReleaseCommand()) > 0 {
			serving += "; its release command runs first in each replica, so it may have failed or not finished"
		}
		fmt.Fprintf(stderr, "shipelle: deploy of %s to %s in env %s failed: %s; %s (shipelle logs %s)\n", res.Image, app, label, failure, serving, app)
		return 1
	}
	if problem != "" {
		out["problem"] = problem
		if *asJSON {
			printJSON(stdout, out)
		}
		fmt.Fprintf(stderr, "shipelle: revision %s serves all traffic of %s in env %s, but not all of the deploy is done: %s\n", res.Revision, app, label, problem)
		return 1
	}
	if *asJSON {
		printJSON(stdout, out)
		return 0
	}
	fmt.Fprintf(stdout, "deployed %s to %s in env %s: revision %s is healthy at %s\n", res.Image, app, label, res.Revision, orDash(got.url))
	printGiven(stdout, app, res.Secrets)
	return 0
}
