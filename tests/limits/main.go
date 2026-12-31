package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/env"
)

const (
	agentVar   = "SHIPELLE_TRY_AGENT"
	sessionVar = "SHIPELLE_TRY_SESSION"
	designFile = "docs/design-app-limits.md"

	exitHeld    = 0
	exitBroken  = 1
	exitNoStart = 2
	exitLeft    = 3
)

var prefixPattern = regexp.MustCompile(`^[a-z][a-z0-9]{2,11}$`)

type settings struct {
	server, confirm, prefix, admin, person, journal, design string
	remove                                                  bool
}

type hooks struct {
	http        *http.Client
	az          func(ctx context.Context, args ...string) (string, error)
	probe       func(ctx context.Context) ([]byte, error)
	armURL      string
	registryURL string
	pace        float64
}

type try struct {
	settings
	env             env.Scope
	registry        string
	registryURL     string
	session         string
	admin           caller
	person          caller
	agent           caller
	http            *http.Client
	arm             arm.Client
	report          *report
	out             *cleanWriter
	journal         *journal
	images          map[string]image
	pace            float64
	private         bool
	knowsScopeMaps  bool
	scopeMapsBefore []string
	secret          string
	outRepo         string
	up              map[string]bool
	calls           map[string]string
}

func (t *try) name(part string) string { return t.prefix + "-" + part }
func (t *try) in() string              { return t.name("in") }
func (t *try) two() string             { return t.name("two") }
func (t *try) box() string             { return t.name("box") }
func (t *try) outside() string         { return t.name("out") }
func (t *try) nowhere() string         { return t.name("none") }
func (t *try) dbIn() string            { return t.prefix + "_in" }
func (t *try) dbOut() string           { return t.prefix + "_out" }
func (t *try) inside() []string        { return []string{t.box(), t.in(), t.two()} }
func (t *try) limited() []caller       { return []caller{t.person, t.agent} }

func (t *try) mine(app string) bool {
	return app == t.outside() || slices.Contains(t.inside(), app)
}

func main() {
	if filepath.Base(os.Args[0]) == filepath.Base(probePath) {
		os.Exit(probeMain(os.Args[1:]))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, hooks{
		http: &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		az:   runAz, probe: buildProbe, armURL: arm.Endpoint, pace: 1,
	}))
}

func readSettings(args []string, out io.Writer) (settings, error) {
	var s settings
	fs := flag.NewFlagSet("limits", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&s.server, "server", "", "the address of the install")
	fs.StringVar(&s.confirm, "confirm", "", "the same address again: without it the script only says what it would do")
	fs.StringVar(&s.prefix, "prefix", "trylimit", "what the names of all that it makes begin with")
	fs.StringVar(&s.admin, "admin", "", "the folder that was XDG_CONFIG_HOME when an admin without a limit ran shipelle login")
	fs.StringVar(&s.person, "person", "", "the folder that was XDG_CONFIG_HOME when the limited person ran shipelle login")
	fs.StringVar(&s.journal, "record", "", "the file that keeps what is made (default: limits-try-<prefix>.json in the user's cache folder)")
	fs.StringVar(&s.design, "design", designFile, "the design whose tables are tried")
	fs.BoolVar(&s.remove, "remove", false, "only remove what an earlier run made and left")
	if err := fs.Parse(args); err != nil {
		return s, err
	}
	s.server, s.confirm = strings.TrimRight(s.server, "/"), strings.TrimRight(s.confirm, "/")
	u, err := url.Parse(s.server)
	switch {
	case fs.NArg() > 0:
		return s, fmt.Errorf("%q is not a flag", fs.Arg(0))
	case s.server == "" || err != nil || u.Host == "":
		return s, errors.New("--server must be the address of the install, such as https://shipelle.example.com")
	case !prefixPattern.MatchString(s.prefix):
		return s, errors.New("--prefix must be 3 to 12 lowercase letters and digits, and begin with a letter")
	case s.admin == "" || s.person == "" && !s.remove:
		return s, errors.New("--admin and --person must name the folders of the two sign-ins")
	}
	if s.journal == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return s, err
		}
		s.journal = filepath.Join(cache, "shipelle", "limits-try-"+u.Hostname()+"-"+s.prefix+".json")
	}
	return s, nil
}

func (t *try) stored(dir string) auth.TokenSource {
	return hiding{auth.Stored{Path: auth.CredentialsPath(dir), Server: t.server, Clerk: auth.Clerk{HTTP: t.http}}, t.report}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, h hooks) int {
	s, err := readSettings(args, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return exitHeld
	}
	if err != nil {
		fmt.Fprintln(stdout, err)
		return exitNoStart
	}
	design, err := os.ReadFile(s.design)
	if err != nil {
		fmt.Fprintln(stdout, "run the script from the root of the repository:", err)
		return exitNoStart
	}
	rep, err := newReport(string(design))
	if err != nil {
		fmt.Fprintln(stdout, err)
		return exitNoStart
	}
	t := &try{settings: s, http: h.http, report: rep, out: &cleanWriter{report: rep, to: stdout}, pace: h.pace, session: getenv(sessionVar), up: map[string]bool{}, calls: map[string]string{}}
	rep.hide(t.session, getenv(agentVar))
	t.admin = caller{"admin", t.stored(s.admin)}
	t.person = caller{"person", t.stored(s.person)}
	t.agent = caller{"agent", fixedToken(getenv(agentVar))}
	if err := t.start(ctx, h); err != nil {
		t.out.line("nothing is made: %s", oneLine(err.Error()))
		return exitNoStart
	}
	if t.confirm != t.server {
		t.out.line("nothing is made. To go on, add --confirm %s", t.server)
		return exitNoStart
	}
	if t.settings.remove {
		return t.finish(0)
	}
	if err := t.ready(ctx, h); err != nil {
		t.out.line("nothing is made: %s", oneLine(err.Error()))
		return exitNoStart
	}
	t.guarded(ctx)
	if ctx.Err() != nil {
		t.report.lose("it was stopped")
	}
	var text strings.Builder
	failed := rep.write(&text)
	t.out.line("%s", text.String())
	return t.finish(failed)
}

func (t *try) guarded(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			t.report.lose(fmt.Sprint("the script failed: ", r))
		}
	}()
	t.tryAll(ctx)
}

func (t *try) finish(failed int) int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if t.removeAll(ctx) > 0 {
		return exitLeft
	}
	if failed > 0 {
		return exitBroken
	}
	if t.report.anyLost() {
		return exitLeft
	}
	return exitHeld
}

func (t *try) start(ctx context.Context, h hooks) error {
	r := t.call(ctx, t.admin, http.MethodGet, "/v1/env", nil)
	if r.err != nil {
		return fmt.Errorf("the admin gets no answer from %s: %w", t.server, r.err)
	}
	if !r.ok() {
		return errors.New("the admin gets " + r.String())
	}
	if r.body["apps"] != nil {
		return errors.New("the sign-in of --admin has a limit")
	}
	t.env = env.Scope{Name: r.text("env"), Subscription: r.text("subscription"), ResourceGroup: r.text("resourceGroup")}
	t.registry = r.text("registry")
	if t.env.Subscription == "" || t.env.ResourceGroup == "" || t.registry == "" {
		return errors.New("the install does not name its subscription, resource group and registry")
	}
	t.registryURL = h.registryURL
	if t.registryURL == "" {
		t.registryURL = "https://" + t.registry
	}
	t.arm = arm.Client{BaseURL: h.armURL, Scope: t.env, Tokens: hiding{&azToken{subscription: t.env.Subscription, az: h.az}, t.report}, HTTP: h.http}
	t.out.line("install:       %s, environment %s", t.server, t.env.Name)
	t.out.line("subscription:  %s, resource group %s", t.env.Subscription, t.env.ResourceGroup)
	var known bool
	var err error
	if t.journal, known, err = readJournal(t.settings.journal, t.server); err != nil {
		return err
	}
	if t.settings.remove {
		t.out.line("it removes only what its record names, %s:", t.settings.journal)
		for _, i := range t.journal.Items {
			t.out.line("  the %s %s", i.Kind, i.Name)
		}
		if !known {
			t.out.line("  nothing, because there is no such record")
		}
		return nil
	}
	if known {
		return fmt.Errorf("an earlier run left something: its record is %s. Run the script with --remove first", t.settings.journal)
	}
	t.out.line("it makes:      the apps %s and %s, each with an image, secrets, tokens, a volume, a bucket and Redis keys where the install has them", strings.Join(t.inside(), ", "), t.outside())
	t.out.line("               the databases %s and %s, when the install has Postgres", t.dbIn(), t.dbOut())
	t.out.line("               registry sign-ins for an hour, and the scope maps of the limit")
	t.out.line("               while an app is private: its address in the shared Entra application, only when the install has a private app already")
	t.out.line("it changes:    nothing else, and at the end it removes all of these")
	return nil
}

func (t *try) ready(ctx context.Context, h hooks) error {
	for _, who := range t.limited() {
		r := t.call(ctx, who, http.MethodGet, "/v1/env", nil)
		if !r.ok() {
			return fmt.Errorf("the %s gets %s", who.label, r)
		}
		var apps []string
		list, _ := r.body["apps"].([]any)
		for _, a := range list {
			name, _ := a.(string)
			apps = append(apps, name)
		}
		slices.Sort(apps)
		if !slices.Equal(apps, t.inside()) {
			return fmt.Errorf("the entry of the %s must be deployer:%s, and it is limited to %q", who.label, strings.Join(t.inside(), "+"), strings.Join(apps, "+"))
		}
	}
	if err := t.nothingThere(ctx); err != nil {
		return err
	}
	var err error
	if t.scopeMapsBefore, err = t.limitScopeMaps(ctx); err != nil {
		t.out.line("the scope maps of the registry cannot be listed, so new ones are not removed: %s", armWhy(err))
	}
	t.knowsScopeMaps = err == nil
	t.out.line("building the probe that runs in the apps")
	probe, err := h.probe(ctx)
	if err != nil {
		return err
	}
	roots, err := trustedRoots()
	if err != nil {
		return err
	}
	layer, diffID, err := probeLayer(probe, roots)
	if err != nil {
		return err
	}
	t.images = map[string]image{}
	for _, tag := range []string{"v1", "v2"} {
		if t.images[tag], err = newImage(layer, diffID, tag); err != nil {
			return err
		}
	}
	return nil
}

func (t *try) nothingThere(ctx context.Context) error {
	r := t.call(ctx, t.admin, http.MethodGet, "/v1/apps", nil)
	if !r.ok() {
		return errors.New("the apps cannot be listed: " + r.String())
	}
	for _, a := range append(rows(r, "apps"), rows(r, "sandboxes")...) {
		if name, _ := a["name"].(string); t.mine(name) {
			return fmt.Errorf("there is an app %s already, and the script did not make it: choose another --prefix", name)
		}
	}
	var found azureApp
	if err := t.arm.Get(ctx, appsPath+t.outside(), appsAPI, &found); !errors.Is(err, arm.ErrNotFound) {
		if err == nil {
			err = errors.New("there is one already")
		}
		return fmt.Errorf("asking Azure for the app %s: %s", t.outside(), armWhy(err))
	}
	for _, app := range append(t.inside(), t.outside()) {
		r := t.call(ctx, t.admin, http.MethodGet, "/v1/apps/"+app+"/secrets", nil)
		names, _ := r.body["names"].([]any)
		if !r.ok() || len(names) > 0 {
			return fmt.Errorf("the app %s must have no secrets: %s, %d secrets", app, r, len(names))
		}
	}
	if r := t.call(ctx, t.admin, http.MethodGet, "/v1/storage", nil); r.ok() {
		for _, b := range rows(r, "buckets") {
			if name, _ := b["name"].(string); t.mine(name) {
				return fmt.Errorf("there is a bucket %s already: choose another --prefix", name)
			}
		}
	}
	for _, db := range []string{t.dbIn(), t.dbOut()} {
		if server, err := t.databaseServer(ctx, db); err == nil && server != "" {
			return fmt.Errorf("there is a database %s already: choose another --prefix", db)
		}
	}
	return nil
}
