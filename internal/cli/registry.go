package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/secretname"
)

func (d deps) runDocker() func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if d.docker != nil {
		return d.docker
	}
	return func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
		return cmd.Run()
	}
}

func createApp(d deps, args []string, stdout, stderr io.Writer) int {
	fs, envName, asJSON, err := readFlags("apps create", args, nil)
	if err != nil || fs.NArg() != 1 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle apps create <app> [--env NAME] [--json]")
		return 2
	}
	app := fs.Arg(0)
	if err := secretname.CheckApp(app); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n", err)
		return 2
	}
	c, label, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	res, err := c.CreateApp(context.Background(), app)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not serve apps create yet: it needs a newer shipelle server release\n", label)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: apps create %s: %v\n", app, err)
		return 1
	}
	if *asJSON {
		printJSON(stdout, res)
		return 0
	}
	state := "not deployed yet"
	if res.Deployed {
		state = "already deployed"
	}
	fmt.Fprintf(stdout, "app %s in env %s: %s; its images go to %s\n", app, label, state, res.Repository)
	fmt.Fprintln(stdout, "next:")
	fmt.Fprintln(stdout, "  shipelle auth docker")
	fmt.Fprintf(stdout, "  docker build -t %s:<tag> .\n", res.Repository)
	fmt.Fprintf(stdout, "  docker push %s:<tag>\n", res.Repository)
	fmt.Fprintf(stdout, "  shipelle deploy --image %s:<tag>\n", app)
	return 0
}

func authCmd(d deps, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "docker" {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle auth docker [--app <app>] [--dir .] [--env NAME] [--json]   logs Docker in to the registry for 1h, to push apps/<app>")
		return 2
	}
	var appName, dir *string
	fs, envName, asJSON, err := readFlags("auth docker", args[1:], func(fs *flag.FlagSet) {
		appName = fs.String("app", "", "with SHIPELLE_API_TOKEN: the app the deploy token pushes (default: the app in --dir's deploy/app.toml); with an entry limited to named apps: only this one of them")
		dir = fs.String("dir", ".", "with SHIPELLE_API_TOKEN and no --app: the app repo holding deploy/app.toml")
	})
	if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "shipelle: usage: shipelle auth docker [--app <app>] [--dir .] [--env NAME] [--json]   logs Docker in to the registry for 1h, to push apps/<app>")
		return 2
	}
	e, err := d.environment(*envName)
	if err != nil {
		return reportOpen(stderr, err)
	}
	app := *appName
	if app == "" && strings.TrimSpace(d.getenvOr()(APITokenEnv)) != "" {
		raw, err := os.ReadFile(filepath.Join(*dir, appconfig.File))
		if err != nil {
			fmt.Fprintf(stderr, "shipelle: auth docker with %s needs --app <app> or %s in --dir: %v\n", APITokenEnv, appconfig.File, err)
			return 2
		}
		if e.name == "" {
			if e, err = d.identify(e); err != nil {
				return reportOpen(stderr, err)
			}
		}
		cfg, err := appconfig.Parse(string(raw), e.name)
		if err != nil {
			reportConfigError(stderr, err)
			return 1
		}
		app = cfg.Name
	}
	if app != "" {
		if err := secretname.CheckApp(app); err != nil {
			fmt.Fprintf(stderr, "shipelle: %v\n", err)
			return 2
		}
	}
	c, label, code := d.openNamed(e, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	tok, err := c.RegistryTokenFor(ctx, app)
	if errors.Is(err, client.ErrNotFound) {
		fmt.Fprintf(stderr, "shipelle: the shipelle server in env %s does not issue registry tokens yet: it needs a newer shipelle server release\n", label)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "shipelle: auth docker: %v\n", err)
		return 1
	}
	login := []string{"login", tok.Registry, "--username", tok.Username, "--password-stdin"}
	if err := d.runDocker()(ctx, login, strings.NewReader(tok.Password), stderr, stderr); err != nil {
		var missing *exec.Error
		if errors.As(err, &missing) {
			fmt.Fprintln(stderr, "shipelle: auth docker needs docker on PATH")
			return 1
		}
		fmt.Fprintf(stderr, "shipelle: docker login to %s failed: %v\n", tok.Registry, err)
		return 1
	}
	if *asJSON {
		res := map[string]any{"env": label, "registry": tok.Registry, "username": tok.Username, "expires": tok.Expires, "repositories": tok.Repositories}
		if len(tok.ReadOnly) > 0 {
			res["readOnly"] = tok.ReadOnly
		}
		if len(tok.LeftOut) > 0 {
			res["leftOut"] = tok.LeftOut
		}
		printJSON(stdout, res)
		return 0
	}
	push := "nothing"
	if tok.Repositories != "" {
		push = tok.Registry + "/" + strings.ReplaceAll(tok.Repositories, ", ", ", "+tok.Registry+"/") + " only"
	}
	fmt.Fprintf(stdout, "docker is logged in to %s as %s until %s; it may push %s\n", tok.Registry, tok.Username, tok.Expires, push)
	if len(tok.ReadOnly) > 0 {
		fmt.Fprintf(stdout, "it may also pull %s/%s\n", tok.Registry, strings.Join(tok.ReadOnly, ", "+tok.Registry+"/"))
	}
	for _, l := range tok.LeftOut {
		fmt.Fprintf(stdout, "left out %s: %s\n", l.App, l.Reason)
	}
	fmt.Fprintf(stdout, "push: docker push %s/apps/<app>:<tag>, then shipelle deploy --image <app>:<tag>\n", tok.Registry)
	return 0
}

func parseImageRef(ref string) (app, tag, registry string, err error) {
	rest := ref
	if host, path, ok := strings.Cut(ref, "/"); ok && strings.Contains(host, ".") {
		registry, rest = host, path
	}
	rest = strings.TrimPrefix(rest, "apps/")
	app, tag, ok := strings.Cut(rest, ":")
	if !ok || tag == "" || strings.Contains(app, "/") {
		return "", "", "", fmt.Errorf("--image wants <app>:<tag>, apps/<app>:<tag> or <registry>/apps/<app>:<tag>, not %q", ref)
	}
	if err := secretname.CheckApp(app); err != nil {
		return "", "", "", err
	}
	if !imageTag.MatchString(tag) {
		return "", "", "", fmt.Errorf("%q is not an image tag (letters, digits, _ . -, up to 128)", tag)
	}
	return app, tag, registry, nil
}
