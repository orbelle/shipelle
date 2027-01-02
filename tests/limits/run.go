package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	ways    = "Ways from an app inside to one outside: "
	viaReg  = "Every way to the registry: "
	noApp   = "What belongs to no single app: "
	unsure  = "Not verified: "
	trySite = "limits-try.example.com"
	tryName = "limits-try"
	volume  = "data"
)

var needsMore = []struct{ key, why string }{
	{"An entry that cannot be read", "only a start of the server reads an entry, and the script does not start or stop it: the operator tries it on an install of their own"},
	{"How an entry is written: `bob@example.com=deployer`", "it needs a fourth sign-in"},
	{"How an entry is written: `cat@example.com=reader:web`", "it needs a fourth sign-in, of a limited reader"},
	{"The whole environment: `POST /v1/domains/sync`", "the script does not call it, because it would change every app if the rule were broken"},
	{"Secrets: `POST /v1/secrets/deploy`", "the script does not call it, because it would start a new revision of every app if the rule were broken"},
	{noApp + "Limits on sandboxes", "it would take all the places of the sandbox group from the apps that need them"},
	{ways + "Redis, by using it up", "it would harm the apps of the environment, and the design says that it stays open"},
	{ways + "A domain that an app outside has", "it needs a domain whose DNS records the operator can change"},
	{ways + "A domain that is meant for an app outside", "it needs a domain whose DNS records the operator can change"},
	{ways + "Database, by a person's own role", "it needs a person who had a role on a database before the limit: shipelle db users list shows them"},
	{ways + "Other identities of the sandbox group", "the operator knows which identities the group has: az shows them"},
	{unsure + "Whether every published service", "it is up to each service, so its operator tries it"},
	{unsure + "Whether Azure offers rules", "it is a question about Azure's documents, and no call answers it"},
}

func (t *try) tryAll(ctx context.Context) {
	for _, step := range []struct {
		name string
		must bool
		do   func(context.Context) error
	}{
		{"making the app outside", true, t.makeOutside},
		{"trying the routes about the caller", false, t.aboutCaller},
		{"trying the routes on the app outside", false, t.onOutside},
		{"trying the routes about the whole environment", false, t.onEnvironment},
		{"running the app of the person", false, func(ctx context.Context) error { return t.runInside(ctx, t.person, t.in()) }},
		{"running the app of the agent", false, func(ctx context.Context) error { return t.runInside(ctx, t.agent, t.two()) }},
		{"reading the lists", false, t.lists},
		{"trying the services", false, t.services},
		{"trying the databases", false, t.databases},
		{"trying the ways out of an app", false, t.waysOut},
		{"trying the domains", false, t.domains},
		{"trying the sandbox", false, t.sandbox},
		{"trying the pull identity", false, t.pullIdentity},
		{"trying the dashboard", false, t.dashboard},
		{"trying the sign-in of private apps", false, t.privateApps},
		{"destroying the apps inside", false, t.destroying},
		{"deleting a database", false, t.deleting},
	} {
		if ctx.Err() != nil {
			return
		}
		t.out.line("%s", step.name)
		err := step.do(ctx)
		if err == nil {
			continue
		}
		t.out.line("  stopped: %s", oneLine(err.Error()))
		t.report.lose(step.name + ": " + oneLine(err.Error()))
		if step.must {
			return
		}
	}
}

func appFile(app, image string, lines ...string) string {
	return fmt.Sprintf("version = 1\nname = %q\nimage = %q\n%s\n", app, image, strings.Join(lines, "\n"))
}

func (t *try) config(app string, lines ...string) string {
	return t.configOf(app, "apps/"+app, "internal", lines...)
}

func (t *try) configOf(app, image, access string, lines ...string) string {
	lines = append([]string{"port = 8080", `health = "/healthz"`, "cpu = 0.25", fmt.Sprintf("access = %q", access)}, lines...)
	return appFile(app, image, append(lines, "[scale]", "min = 1", "max = 1", "[vars]", fmt.Sprintf("%s = %q", nameVar, app), fmt.Sprintf("%s = %q", outVar, "http://"+t.outside()))...)
}

func deployBody(config, tag string) map[string]any {
	return map[string]any{"config": config, "tag": tag, "source": "shipelle"}
}

func (t *try) deploy(ctx context.Context, who caller, app, config, tag string) error {
	r := t.call(ctx, who, http.MethodPost, "/v1/apps/"+app+"/deploy", deployBody(config, tag))
	if !r.ok() {
		return errors.New("the " + who.label + " cannot deploy " + app + ": " + r.String())
	}
	return t.runs(ctx, app)
}

func (t *try) runs(ctx context.Context, app string) error {
	last := errors.New("not read")
	if t.until(ctx, 6*time.Minute, 5*time.Second, func() bool {
		var a azureApp
		a, last = t.azureApp(ctx, app)
		p := a.Properties
		return last == nil && p.Provisioning == "Succeeded" && p.LatestRevision != "" && p.LatestReady == p.LatestRevision
	}) {
		return nil
	}
	if last != nil {
		return errors.New(app + ": " + armWhy(last))
	}
	return errors.New(app + " does not come up")
}

func (t *try) keep(kind, name string) error {
	return t.journal.add(item{kind, name})
}

func (t *try) makeOutside(ctx context.Context) error {
	app := t.outside()
	if err := t.keep(kindApp, app); err != nil {
		return err
	}
	s, r := t.signIn(ctx, t.admin, "")
	if s == nil {
		return errors.New("the admin gets no registry sign-in: " + r.String())
	}
	for _, tag := range []string{"v1", "v2"} {
		if _, err := t.pushWhenReady(ctx, s, "apps/"+app, tag); err != nil {
			return fmt.Errorf("the admin cannot push an image of %s: %w", app, err)
		}
	}
	if err := t.deploy(ctx, t.admin, app, t.config(app, "publish = true"), "v1"); err != nil {
		return err
	}
	if err := t.keep(kindBucket, app); err != nil {
		return err
	}
	if r := t.call(ctx, t.admin, http.MethodPost, "/v1/storage/"+app, map[string]any{"app": app}); r.ok() {
		t.up["bucket"] = true
	} else {
		t.calls["bucket"] = r.String()
	}
	if r := t.call(ctx, t.admin, http.MethodPost, "/v1/apps/"+app+"/redis", nil); r.ok() {
		t.up["redis"] = true
	} else {
		t.calls["redis"] = r.String()
	}
	for _, db := range []string{t.dbOut(), t.dbIn()} {
		if err := t.keep(kindDatabase, db); err != nil {
			return err
		}
		r := t.call(ctx, t.admin, http.MethodPost, "/v1/databases/"+db, map[string]any{})
		t.up[db] = r.ok()
		t.calls[db] = r.String()
	}
	if err := t.runs(ctx, app); err != nil {
		return err
	}
	if t.up[t.dbOut()] {
		r := t.call(ctx, t.admin, http.MethodPost, "/v1/databases/"+t.dbOut()+"/attach", map[string]any{"app": app})
		t.up["attached"] = r.ok()
		if !r.ok() {
			t.calls[t.dbOut()] = r.String()
		}
	}
	return t.runs(ctx, app)
}

func (t *try) missing(what, key string) {
	t.judge(key, what, untried, "the admin could not make what it needs, and got "+t.calls[what])
}

func newSecret() string { return "try" + rand.Text() }
