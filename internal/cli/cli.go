package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/client"
)

var Version = "dev"

type deps struct {
	stdin         io.Reader
	http          *http.Client
	wait          func(ctx context.Context, d time.Duration) bool
	now           func() time.Time
	getenv        func(string) string
	serverTokens  func() (auth.TokenSource, error)
	configDir     func() (string, error)
	openBrowser   func(url string) error
	isTerminal    func(w io.Writer) bool
	stdinTerminal func() bool
	rawTerminal   func() (restore func(), width, height int, err error)
	docker        func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error
	psql          psqlRunner
	executable    func() (string, error)
	seen          *serverVersion
}

func defaultDeps() deps {
	return deps{
		stdin: os.Stdin, http: http.DefaultClient,
		wait: sleep, now: time.Now,
	}
}

type command struct {
	name    string
	summary string
	topic   string
	subs    []string
	run     func(d deps, args []string, stdout, stderr io.Writer) int
}

func commands() []command {
	return []command{
		{name: "login", topic: "auth", summary: "Sign in through Clerk (device sign-in; --json for agents)", run: login},
		{name: "logout", topic: "auth", summary: "Forget the stored sign-in", run: logout},
		{name: "env", topic: "auth", subs: envSubs, summary: "Show the environment's scope, who is signed in and the limits on container apps; env add, list, use and remove keep the environments this machine knows", run: envCmd},
		{name: "apps", topic: "apps", subs: []string{"create"}, summary: "List the apps in an environment, with --json also the tag and digest of each image as fields; apps create <app> sets one up for its first push. With a start-stop token it lists only the apps of the token", run: listApps},
		{name: "images", topic: "apps", subs: []string{"prune"}, summary: "Remove old images of an app from the registry, except the newest, those in use and those you name (images prune)", run: imagesCmd},
		{name: "auth", topic: "auth", subs: []string{"docker"}, summary: "Log Docker in to the registry with a short-lived push token (auth docker)", run: authCmd},
		{name: "tokens", topic: "auth", subs: []string{"create", "list", "revoke"}, summary: "Create, list or revoke an app's deploy or secrets tokens, for a pipeline's SHIPELLE_API_TOKEN (as fly tokens create deploy), or a token that only starts and stops several named apps", run: tokensCmd},
		{name: "status", topic: "apps", summary: "Show one app's revisions, traffic, health and URL, with --json also the tag and digest of its image as fields", run: showStatus},
		{name: "releases", topic: "apps", subs: []string{"rollback"}, summary: "List an app's releases, newest first: version, image, digest, when, by whom, state, and which one serves (as fly releases); releases rollback <version> puts an earlier one back", run: listReleases},
		{name: "logs", topic: "apps", summary: "Show an app's recent logs; --follow keeps polling", run: showLogs},
		{name: "runs", topic: "apps", summary: "Show the runs of an app's scheduled commands: when each ran, its result and its output", run: showRuns},
		{name: "db", topic: "deploy", subs: []string{"list", "create", "delete", "attach", "detach", "users", "backup", "connect"}, summary: "Create, list, delete, attach or detach the environment's Postgres databases, manage who uses them (db users), list the times one can be restored to (db backup) and open psql on one as yourself (db connect), as fly mpg (Entra sign-in, no passwords)", run: db},
		{name: "storage", topic: "storage", subs: []string{"create", "list", "destroy"}, summary: "Create, list or destroy a persistent object storage bucket, its access set on an app as secrets (as fly storage; the Azure Blob API)", run: storageCmd},
		{name: "redis", topic: "deploy", subs: []string{"attach", "detach"}, summary: "Attach or detach an app to the environment's Redis: its address and a credential of the app's own as secrets, for keys under <app>: only", run: redisCmd},
		{name: "data", topic: "data", subs: []string{"list", "describe", "attach", "detach"}, summary: "List and describe the data service's data sets, and attach or detach one to an app (DATA_URL, read with the app's managed identity, no key)", run: dataCmd},
		{name: "services", topic: "services", subs: []string{"list", "describe"}, summary: "List and describe the internal APIs that apps publish (the register), from each service's own markdown", run: servicesCmd},
		{name: "attach", topic: "services", summary: "Attach an app to a published service or one of its data sets: its URL and audience as <SERVICE>_URL and <SERVICE>_AUDIENCE, read with the app's managed identity", run: attachCmd("attach")},
		{name: "detach", topic: "services", summary: "Detach an app from a published service or one of its data sets", run: attachCmd("detach")},
		{name: "proxy", topic: "services", summary: "Call a published service from your machine as an app, through the shipelle server (as fly proxy): run the app locally before deploying it", run: proxyCmd},
		{name: "volumes", topic: "volumes", subs: []string{"create", "list", "destroy"}, summary: "Create, list or destroy an app's volumes, persistent storage mounted through deploy/app.toml [[mounts]] (as fly volumes)", run: volumesCmd},
		{name: "deploy", topic: "deploy", summary: "Deploy deploy/app.toml with an image tag to the env (through the shipelle server)", run: deployApp},
		{name: "prove", topic: "deploy", summary: "Get a signed proof that an app's image digest is healthy in this environment, for the guarded environment after it. Guarded environments are not finished", run: proveApp},
		{name: "requests", topic: "deploy", summary: "List the open requests for a deploy to a guarded environment, or show one: its digest, who asked, its proof and what changes in deploy/app.toml. Guarded environments are not finished", run: requestsCmd},
		{name: "scale", topic: "apps", summary: "Set an app's minimum and maximum replicas", run: scaleApp},
		{name: "restart", topic: "apps", summary: "Restart an app's active revisions", run: appAction("restart", "restarted")},
		{name: "stop", topic: "apps", summary: "Stop an app", run: appAction("stop", "stopped")},
		{name: "start", topic: "apps", summary: "Start a stopped app", run: appAction("start", "started")},
		{name: "destroy", topic: "apps", summary: "Delete an app (needs its name to confirm)", run: destroyApp},
		{name: "exec", topic: "apps", summary: "Open a shell in a running replica, or run one command with -- (through the shipelle server)", run: execApp},
		{name: "certs", topic: "apps", subs: []string{"add", "remove"}, summary: "Give an app a domain of its own with a certificate, or take it off again (as fly certs); prints the DNS records to make while they are missing", run: certsCmd},
		{name: "domains", topic: "server", subs: []string{"sync"}, summary: "Bind <app>.<domain> on every public or private app with the current wildcard certificate (domains sync)", run: domains},
		{name: "release", topic: "server", summary: "Release the shipelle server: it runs image shipelle:<tag> (through the shipelle server)", run: releaseCmd},
		{name: "proof-key", topic: "server", subs: []string{"replace"}, summary: "Show the public key of this environment's health proofs, or have the server replace the key (proof-key replace); for an admin. Guarded environments are not finished", run: proofKeyCmd},
		{name: "check", topic: "server", subs: []string{"login"}, summary: "Check the shipelle server's Clerk sign-in is ready (check login; headless, signs nobody in)", run: checkCmd},
		{name: "test", topic: "server", summary: "Run the environment's smoke, isolation and control tests through the shipelle server", run: testCmd},
		{name: "secrets", topic: "secrets", subs: []string{"list", "get", "set", "import", "unset", "deploy", "sync", "export", "access"}, summary: "List, set, import, unset, deploy, sync or export an app's secrets, its environment variables (values on stdin); access marks the ones an agent never reads", run: secrets},
		{name: "settings", topic: "secrets", summary: "Show whether an agent may read secret values with your sign-in, and which setting decides (change it on the dashboard's Settings page)", run: settingsCmd},
		{name: "init", topic: "deploy", summary: "Write a starter deploy/app.toml and check the Dockerfile", run: initApp},
		{name: "config", topic: "deploy", summary: "Validate deploy/app.toml and show it for an environment", run: showConfig},
		{name: "schema", topic: "deploy", summary: "Print the JSON Schema of deploy/app.toml", run: printSchema},
		{name: "skill", topic: "overview", subs: []string{"install"}, summary: "Write the shipelle Agent Skill into an app repo for Claude, Cursor and agy (skill install)", run: skillCmd},
		{name: "update", topic: "overview", summary: "Install the shipelle server's version of the CLI in place of this one, sha256-checked (as fly version update); --check only reports", run: updateCmd},
		{name: "help", topic: "overview", summary: "Show help: shipelle help <topic|command>, shipelle help --json", run: helpCmd},
		{name: "version", topic: "overview", summary: "Print the shipelle version", run: func(_ deps, _ []string, stdout, _ io.Writer) int {
			printVersion(stdout)
			return 0
		}},
	}
}

func Run(args []string, stdout, stderr io.Writer) int {
	return runWith(defaultDeps(), args, stdout, stderr)
}

func runWith(d deps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("shipelle", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	showVersion, showHelp, showSkill := globalFlags(fs)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintf(stderr, "shipelle: %v\n\n", err)
		usage(stderr)
		return 2
	}
	if *showVersion {
		printVersion(stdout)
		return 0
	}
	if *showSkill {
		_, _ = io.WriteString(stdout, skillText())
		return 0
	}
	rest := fs.Args()
	if *showHelp || len(rest) == 0 {
		usage(stdout)
		return 0
	}
	for _, c := range commands() {
		if c.name == rest[0] {
			if c.name == "update" {
				return c.run(d, rest[1:], stdout, stderr)
			}
			wd, seen := watchVersion(d)
			code := c.run(wd, rest[1:], stdout, stderr)
			updateNotice(d, seen, stderr)
			return code
		}
	}
	fmt.Fprintf(stderr, "shipelle: unknown command %q\n\n", rest[0])
	usage(stderr)
	return 2
}

func showEnv(d deps, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	envName := envFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil || fs.NArg() != 0 {
		return envUsageError(stderr, "")
	}
	c, _, code := operateClient(d, *envName, stderr)
	if code != 0 {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	v, err := c.Env(ctx)
	if err != nil {
		return readFail(stderr, err)
	}
	if *asJSON {
		printJSON(stdout, v)
		return 0
	}
	fmt.Fprintf(stdout, "account         %s\nenv             %s\nsubscription    %s\nresource group  %s\nlocation        %s\n", v.Account, v.Env, v.Subscription, v.ResourceGroup, v.Location)
	if l := v.AppLimits; l != nil {
		fmt.Fprintf(stdout, "app limits      %s\n", appLimits(*l))
	}
	if len(v.Apps) > 0 {
		fmt.Fprintf(stdout, "limited to      %s\n", strings.Join(v.Apps, ", "))
	}
	return 0
}

func appLimits(l client.AppLimits) string {
	var out []string
	if l.Count > 0 {
		out = append(out, fmt.Sprintf("container apps %d", l.Count))
	}
	if l.CPU > 0 {
		out = append(out, "cpu "+strconv.FormatFloat(l.CPU, 'f', -1, 64))
	}
	if l.Memory != "" {
		out = append(out, "memory "+l.Memory)
	}
	if l.Replicas > 0 {
		out = append(out, fmt.Sprintf("replicas of one app %d", l.Replicas))
	}
	return "at most " + strings.Join(out, ", ")
}

func printVersion(w io.Writer) {
	fmt.Fprintf(w, "shipelle %s\n", Version)
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "shipelle: developer tooling for the container environments")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  shipelle <command> [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, c := range commands() {
		fmt.Fprintf(w, "  %-10s %s\n", c.name, c.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "  --version  print the shipelle version")
	fmt.Fprintln(w, "  --skill    print the Agent Skill for agents (shipelle skill install writes it into a repo)")
	fmt.Fprintln(w, "  -h, --help show this help")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Command flags:")
	fmt.Fprintln(w, "  --env      the environment, by name (default: SHIPELLE_ENV, else the default environment; shipelle env list)")
	fmt.Fprintln(w, "  --json     print JSON")
	fmt.Fprintln(w, "  --dir      the app repo (init, config; default .)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Help topics (shipelle help <topic>):")
	for _, t := range topics {
		fmt.Fprintf(w, "  %-10s %s\n", t.name, t.summary)
	}
}
