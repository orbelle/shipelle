package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/secretname"
)

func namesOf(list []map[string]any) string {
	var out []string
	for _, m := range list {
		name, _ := m["name"].(string)
		out = append(out, name)
	}
	return strings.Join(out, " ")
}

func (t *try) services(ctx context.Context) error {
	const attach, detach, way, group = "`POST /v1/services/{service}/attach`", "`POST /v1/services/{service}/detach`", ways + "Attaching a service", noApp + "Published services"
	out := "/v1/services/" + t.outside()
	full := t.call(ctx, t.admin, http.MethodGet, "/v1/services", nil)
	for _, who := range t.limited() {
		for _, key := range []string{"`GET /v1/services`", group} {
			t.allowed(ctx, key, "reads the register", who, http.MethodGet, "/v1/services", nil, func(r reply) string {
				if namesOf(rows(r, "services")) != namesOf(rows(full, "services")) {
					return "it is not the register that the admin sees"
				}
				return ""
			})
		}
		t.allowed(ctx, "`GET /v1/services/{service}`", "a service outside", who, http.MethodGet, out, nil, nil)
		t.allowed(ctx, "`GET /v1/services/{service}/{dataset}`", "a service outside", who, http.MethodGet, out+"/"+trialSet, nil, nil)
		for _, key := range []string{attach, way, group} {
			t.refusedAlike(ctx, key, "a service outside", who, http.MethodPost, "/v1/services/{it}/attach", map[string]any{"app": t.in(), "dataset": trialSet}, "this is about {it}", t.outside(), t.nowhere())
		}
		t.refused(ctx, attach, "an app outside to a service inside", who, http.MethodPost, "/v1/services/"+t.in()+"/attach", map[string]any{"app": t.outside(), "dataset": trialSet}, "this is about "+t.outside())
		t.refusedAlike(ctx, detach, "a service outside that the app is not attached to", who, http.MethodPost, "/v1/services/{it}/detach", map[string]any{"app": t.in(), "dataset": trialSet}, "this is about {it}", t.outside(), t.nowhere())
		r := t.call(ctx, who, http.MethodGet, "/v1/data/attachments", nil)
		v := broken
		if r.status == http.StatusUnauthorized || r.status == http.StatusForbidden {
			v = holds
		} else if r.status >= 500 || r.err != nil {
			v = untried
		}
		t.judge("`GET /v1/data/attachments`", who.label, v, r.String())
	}
	t.dataSets(ctx)
	r := t.allowed(ctx, attach, "both inside", t.person, http.MethodPost, "/v1/services/"+t.two()+"/attach", map[string]any{"app": t.in(), "dataset": trialSet}, nil)
	_ = t.runs(ctx, t.in())
	t.proxied(ctx)
	if r.ok() {
		t.allowed(ctx, detach, "both inside", t.agent, http.MethodPost, "/v1/services/"+t.two()+"/detach", map[string]any{"app": t.in(), "dataset": trialSet}, nil)
	}
	return t.runs(ctx, t.in())
}

func (t *try) dataSets(ctx context.Context) {
	all := t.call(ctx, t.admin, http.MethodGet, "/v1/data", nil)
	set := "limits-try"
	if list, _ := all.body["datasets"].([]any); len(list) > 0 {
		switch first := list[0].(type) {
		case string:
			set = first
		case map[string]any:
			if name, _ := first["name"].(string); name != "" {
				set = name
			}
		}
	}
	for _, who := range t.limited() {
		t.allowed(ctx, "`GET /v1/data`", "reads the data sets", who, http.MethodGet, "/v1/data", nil, nil)
		t.allowed(ctx, "`GET /v1/data/{dataset}`", "reads one", who, http.MethodGet, "/v1/data/"+set, nil, nil)
		t.refused(ctx, "`POST /v1/data/{dataset}/attach`", "when the data service is outside", who, http.MethodPost, "/v1/data/"+set+"/attach", map[string]any{"app": t.in()}, "this is about ")
		t.refused(ctx, "`POST /v1/data/{dataset}/detach`", "one that the app is not attached to", who, http.MethodPost, "/v1/data/"+set+"/detach", map[string]any{"app": t.in()}, "this is about ")
	}
}

func (t *try) proxied(ctx context.Context) {
	const route, way, redirect = "`/v1/proxy/{service}/{app}/{path...}`", ways + "`shipelle proxy`", ways + "A published app that answers with a redirect"
	for _, who := range t.limited() {
		for _, key := range []string{route, way} {
			t.refusedAlike(ctx, key, "a service outside that the app is not attached to", who, http.MethodGet, "/v1/proxy/{it}/"+t.in()+"/healthz", nil, "this is about {it}", t.outside(), t.nowhere())
			t.refused(ctx, key, "as an app outside", who, http.MethodGet, "/v1/proxy/"+t.in()+"/"+t.outside()+"/healthz", nil, "this is about "+t.outside())
		}
		t.allowed(ctx, route, "a service inside", who, http.MethodGet, "/v1/proxy/"+t.two()+"/"+t.in()+"/healthz", nil, nil)
		r := t.call(ctx, who, http.MethodGet, "/v1/proxy/"+t.two()+"/"+t.in()+"/go", nil)
		switch {
		case strings.Contains(r.raw, "app "+t.outside()):
			t.judge(redirect, who.label+", a redirect to an app outside", broken, "the server followed it")
		case r.status == http.StatusFound:
			t.judge(redirect, who.label+", a redirect to an app outside", holds, "the server gives back the redirect (302)")
		default:
			t.judge(redirect, who.label+", a redirect to an app outside", untried, r.String())
		}
	}
	body := map[string]any{"app": t.in(), "dataset": trialSet}
	if r := t.call(ctx, t.admin, http.MethodPost, "/v1/services/"+t.outside()+"/attach", body); !r.ok() {
		t.judge(route, "a service outside that the admin attached", untried, r.String())
		return
	}
	_ = t.runs(ctx, t.in())
	for _, who := range t.limited() {
		t.allowed(ctx, route, "a service outside that the admin attached", who, http.MethodGet, "/v1/proxy/"+t.outside()+"/"+t.in()+"/healthz", nil, nil)
	}
	t.allowed(ctx, "`POST /v1/services/{service}/detach`", "a service outside that the admin attached", t.person, http.MethodPost, "/v1/services/"+t.outside()+"/detach", body, nil)
	_ = t.runs(ctx, t.in())
}

func (t *try) databases(ctx context.Context) error {
	const list, detach, backups, users, connect = "`GET /v1/databases`", "`POST /v1/databases/{db}/detach`", "`GET /v1/databases/{db}/backups`", "`GET /v1/databases/{db}/users`", "`GET /v1/databases/{db}/connect`"
	const shared, catalogue, roles = ways + "Database that two apps share", ways + "Names of databases", unsure + "That Azure lets the server list the owners"
	if !t.up[t.dbIn()] || !t.up[t.dbOut()] {
		for _, key := range []string{list, detach, backups, users, connect, shared, catalogue, roles, ways + "Database, by an app"} {
			t.missing(t.dbIn(), key)
		}
		return nil
	}
	for _, app := range []string{t.in(), t.two()} {
		r := t.call(ctx, t.admin, http.MethodPost, "/v1/databases/"+t.dbIn()+"/attach", map[string]any{"app": app})
		if !r.ok() {
			t.judge(roles, "a role for "+app, untried, r.String())
			return errors.New("the admin cannot attach the database: " + r.String())
		}
		if err := t.runs(ctx, app); err != nil {
			return err
		}
	}
	t.up["database"] = true
	for _, who := range t.limited() {
		t.allowed(ctx, list, "lists them", who, http.MethodGet, "/v1/databases", nil, func(r reply) string {
			if named(rows(r, "databases"), t.dbIn()) == nil {
				return "the database of an app inside is not in the list"
			}
			if named(rows(r, "databases"), t.dbOut()) != nil {
				return "the database of an app outside is in the list"
			}
			return ""
		})
		for key, what := range map[string]string{backups: "backups", users: "users", connect: "connect"} {
			t.refusedAlike(ctx, key, "the database of an app outside", who, http.MethodGet, "/v1/databases/{it}/"+what, nil, "the database {it}", t.dbOut(), t.prefix+"_none")
			if key != connect {
				t.allowed(ctx, key, "the database of an app inside", who, http.MethodGet, "/v1/databases/"+t.dbIn()+"/"+what, nil, nil)
			}
		}
		t.connects(ctx, who)
		t.refusedAlike(ctx, detach, "a database that the app is not attached to", who, http.MethodPost, "/v1/databases/{it}/detach", map[string]any{"app": t.in()}, "the database {it}", t.dbOut(), t.prefix+"_none")
		t.refused(ctx, detach, "an app outside", who, http.MethodPost, "/v1/databases/"+t.dbOut()+"/detach", map[string]any{"app": t.outside()}, "this is about "+t.outside())
	}
	for _, app := range []string{t.in(), t.two()} {
		f, err := t.ask(ctx, t.person, app, question{Do: "postgres"})
		v, got := holds, "it signs in, as the design says that it stays open"
		names := fmt.Sprintf("it counts %d databases and roles, as the design says that it stays open", f.Count)
		if err != nil {
			v, got, names = untried, oneLine(err.Error()), oneLine(err.Error())
		} else if !f.Got {
			v, got, names = untried, f.Why, f.Why
		}
		t.judge(shared, "from the app "+app, v, got)
		t.judge(catalogue, "from the app "+app, v, names)
	}
	r := t.allowed(ctx, detach, "an app inside", t.agent, http.MethodPost, "/v1/databases/"+t.dbIn()+"/detach", map[string]any{"app": t.two()}, nil)
	revoked, _ := r.body["revoked"].(bool)
	switch {
	case r.ok() && revoked:
		t.judge(roles, "a role is made and removed", holds, r.String())
	case !r.limited():
		t.judge(roles, "a role is made and removed", untried, r.String()+", and it does not say that the role is removed")
	}
	return t.runs(ctx, t.two())
}

func (t *try) connects(ctx context.Context, who caller) {
	r := t.call(ctx, who, http.MethodGet, "/v1/databases/"+t.dbIn()+"/connect", nil)
	v, got := holds, "the limit lets it on, and the next check answers: "+r.String()
	switch {
	case r.limited():
		v, got = broken, r.String()
	case tooWeak(r):
		v, got = untried, r.String()
	}
	t.judge("`GET /v1/databases/{db}/connect`", who.label+", the database of an app inside", v, got)
}

func (t *try) waysOut(ctx context.Context) error {
	for key, c := range map[string]struct{ path, got string }{
		ways + "The environment's network": {"/healthz", "the app inside reaches the app outside with no sign-in, as the design says that it stays open"},
		ways + "Asking a service":          {"/docs/" + trialSet, "the service does not ask, and lets the app in"},
	} {
		f, err := t.ask(ctx, t.person, t.in(), question{Do: "get", URL: "http://" + t.outside() + c.path})
		switch {
		case err != nil:
			t.judge(key, "from the app inside", untried, oneLine(err.Error()))
		case f.App == t.outside():
			t.judge(key, "from the app inside", holds, c.got)
		default:
			t.judge(key, "from the app inside", untried, fmt.Sprintf("the app outside does not answer it (%d %s)", f.Status, f.Why))
		}
	}
	t.globals(ctx)
	return nil
}

func (t *try) globals(ctx context.Context) {
	key := ways + "Global secrets"
	r := t.call(ctx, t.admin, http.MethodGet, "/v1/secrets", nil)
	var vars []string
	list, _ := r.body["names"].([]any)
	for _, n := range list {
		name, _ := n.(string)
		if v, ok := secretname.EnvName(name); ok {
			vars = append(vars, v)
		}
	}
	if len(vars) == 0 {
		t.judge(key, "from the app inside", untried, "the environment has no global secret")
		return
	}
	f, err := t.ask(ctx, t.person, t.in(), question{Do: "env", Names: vars})
	switch {
	case err != nil:
		t.judge(key, "from the app inside", untried, oneLine(err.Error()))
	case f.Got:
		t.judge(key, "from the app inside", holds, fmt.Sprintf("the app has all %d, as the design says that it stays open", len(vars)))
	default:
		t.judge(key, "from the app inside", broken, "the app lacks "+strings.Join(f.Lacks, ", "))
	}
}

func (t *try) domains(ctx context.Context) error {
	const add, remove, id = "`POST /v1/apps/{app}/certs/{domain}`", "`DELETE /v1/apps/{app}/certs/{domain}`", unsure + "Whether the verification id"
	app := t.two()
	r := t.call(ctx, t.agent, http.MethodPost, "/v1/apps/"+app+"/deploy", deployBody(t.configOf(app, "apps/"+app, "public"), "v1"))
	if !r.ok() {
		return errors.New("the agent cannot make its app public: " + r.String())
	}
	if err := t.runs(ctx, app); err != nil {
		return err
	}
	if _, domain, ok := strings.Cut(r.text("url"), "https://"+app+"."); ok {
		t.refusedAlike(ctx, add, "the name of an app outside", t.agent, http.MethodPost, "/v1/apps/"+app+"/certs/{it}."+domain, nil, "the domain {it}."+domain, t.outside(), t.nowhere())
	} else {
		t.judge(add, "the name of an app outside", untried, "the environment has no domain of its own")
	}
	added := t.call(ctx, t.agent, http.MethodPost, "/v1/apps/"+app+"/certs/"+trySite, nil)
	v, got := holds, "the limit lets it on, and the DNS records decide: "+added.String()
	switch {
	case added.limited():
		v, got = broken, added.String()
	case tooWeak(added):
		v, got = untried, added.String()
	}
	t.judge(add, "agent, a domain that no app has", v, got)
	t.refused(ctx, remove, "a domain that the app does not have", t.agent, http.MethodDelete, "/v1/apps/"+app+"/certs/"+trySite, nil, "the domain "+trySite)
	one, err := t.azureApp(ctx, app)
	other, err2 := t.azureApp(ctx, t.outside())
	switch a, b := one.Properties.Verification, other.Properties.Verification; {
	case errors.Join(err, err2) != nil || a == "" || b == "":
		t.judge(id, "two apps", untried, "Azure does not show it")
	case a == b:
		t.judge(id, "two apps", holds, "both have the same, so the record does not keep a domain from other apps")
	default:
		t.judge(id, "two apps", broken, "each has its own, so the record would keep a domain from other apps")
	}
	return t.deploy(ctx, t.agent, app, t.config(app, "publish = true"), "v1")
}

func (t *try) sandbox(ctx context.Context) error {
	const run, build, network, reach = "`POST /v1/apps/{app}/exec`", ways + "The build of another app's sandbox", ways + "The network of a sandbox", unsure + "What a sandbox can reach"
	app := t.box()
	if err := t.keep(kindApp, app); err != nil {
		return err
	}
	s, r := t.signIn(ctx, t.person, "?app="+app)
	if s == nil {
		return errors.New("no registry sign-in for " + app + ": " + r.String())
	}
	t.keepScopeMapOf(ctx, s.name)
	if _, err := t.pushWhenReady(ctx, s, "apps/"+app, "v1"); err != nil {
		return fmt.Errorf("the person cannot push to %s: %w", app, err)
	}
	body := deployBody(appFile(app, "apps/"+app, `type = "sandbox"`, "cpu = 1", "[vars]", fmt.Sprintf("%s = %q", nameVar, app)), "v1")
	body["revision"] = t.outside() + "--d1"
	r = t.call(ctx, t.person, http.MethodPost, "/v1/apps/"+app+"/deploy", body)
	v := broken
	if r.status == http.StatusBadRequest && strings.Contains(r.why(), "revision") {
		v = holds
	}
	t.judge(build, "person, the revision of an app outside", v, r.String())
	delete(body, "revision")
	body["timeoutSeconds"] = 600
	t.until(ctx, 10*time.Minute, 5*time.Second, func() bool {
		r = t.call(ctx, t.person, http.MethodPost, "/v1/apps/"+app+"/deploy", body)
		if r.text("revision") != "" {
			body["revision"] = r.text("revision")
		}
		return !r.ok() || r.text("state") == "done"
	})
	if r.text("state") != "done" {
		for _, key := range []string{run, network, reach} {
			t.judge(key, "person", untried, "no sandbox runs: "+r.String())
		}
		return nil
	}
	question, err := json.Marshal(question{Do: "get", URL: "http://" + t.outside() + "/healthz"})
	if err != nil {
		return err
	}
	for _, who := range t.limited() {
		r = t.allowed(ctx, run, "runs a command", who, http.MethodPost, "/v1/apps/"+app+"/exec", map[string]any{"command": []string{probePath, "ask", string(question)}}, nil)
	}
	f, ok := answered(r.text("stdout"))
	for _, key := range []string{network, reach} {
		switch {
		case !ok:
			t.judge(key, "from the sandbox", untried, "the command gives no answer")
		case f.App == t.outside():
			t.judge(key, "from the sandbox", holds, "it reaches the app outside, as the design says that it stays open")
		default:
			t.judge(key, "from the sandbox", holds, fmt.Sprintf("it does not reach the app outside by its short name (%d %s); the operator checks the rules of the group", f.Status, f.Why))
		}
	}
	return nil
}

func (t *try) privateApps(ctx context.Context) error {
	const way, open = ways + "The sign-in of private apps", unsure + "Whether code in one private app"
	app := t.outside()
	cannot := func(why string) error {
		t.judge(way, "admin", untried, why)
		t.judge(open, "from the app inside", untried, why)
		return nil
	}
	list := rows(t.call(ctx, t.admin, http.MethodGet, "/v1/apps", nil), "apps")
	if !slices.ContainsFunc(list, func(a map[string]any) bool { return a["access"] == "private" }) {
		return cannot("the environment has no private app yet, and the first one could make a new secret of the shared Entra application, which the script does not")
	}
	r := t.call(ctx, t.admin, http.MethodPost, "/v1/apps/"+app+"/deploy", deployBody(t.configOf(app, "apps/"+app, "private"), "v1"))
	if !r.ok() {
		return cannot("no private app: " + r.String())
	}
	if err := t.runs(ctx, app); err != nil {
		return cannot(err.Error())
	}
	a, err := t.azureApp(ctx, app)
	host := a.Properties.Configuration.Ingress.FQDN
	if err != nil || host == "" {
		return cannot("Azure does not show the address of the private app")
	}
	address := "https://" + host + "/healthz"
	f, err := t.ask(ctx, t.person, t.in(), question{Do: "get", URL: address})
	switch {
	case err != nil:
		return cannot(oneLine(err.Error()))
	case f.App != "":
		t.judge(way, "from the app inside, with no sign-in", broken, "the private app answers")
	case f.Status == 0:
		return cannot("the private app is not reached: " + f.Why)
	default:
		t.judge(way, "from the app inside, with no sign-in", holds, fmt.Sprintf("the private app asks for one (%d)", f.Status))
	}
	f, err = t.ask(ctx, t.person, t.in(), question{Do: "sign-in", URL: address})
	switch {
	case err != nil:
		t.judge(open, "from the app inside", untried, oneLine(err.Error()))
	case f.Got:
		t.judge(open, "from the app inside", broken, "its own token opens the private app outside")
	case f.Client == "":
		t.judge(open, "from the app inside", untried, f.Why)
	default:
		t.judge(open, "from the app inside", holds, "it cannot: "+f.Why)
	}
	return nil
}

func (t *try) destroying(ctx context.Context) error {
	const destroy, way, repository, again = "`DELETE /v1/apps/{app}`", viaReg + "`shipelle destroy`", ways + "The repository of an app inside", ways + "Database, by an app"
	in, two, out := t.in(), t.two(), t.outside()
	borrowed := map[string]any{"config": t.configOf(out, "apps/"+in, "internal"), "tag": "v1"}
	r := t.call(ctx, t.admin, http.MethodPost, "/v1/apps/"+out+"/deploy", borrowed)
	shared, why := r.ok(), r.String()
	if shared {
		if err := t.runs(ctx, out); err != nil {
			return err
		}
	}
	for _, key := range []string{destroy, way} {
		if key == destroy {
			r = t.call(ctx, t.agent, http.MethodDelete, "/v1/apps/"+two, map[string]any{"confirm": two})
		}
		v, got := untried, r.String()
		if r.limited() {
			v = broken
		} else if r.ok() {
			v, got = holds, "it goes with its repository"
			if r.text("repositoryRemoved") == "" {
				v, got = broken, "its repository stays"
			}
		}
		t.judge(key, "agent, an app inside", v, got)
	}
	r = t.call(ctx, t.person, http.MethodDelete, "/v1/apps/"+in, map[string]any{"confirm": in})
	kept := r.text("repositoryKept") != ""
	for _, key := range []string{destroy, way, repository} {
		v, got := untried, r.String()
		switch {
		case r.limited():
			v = broken
		case r.ok() && !shared:
			got += ", but the app outside could not run an image of it: " + why
		case r.ok() && !kept:
			v, got = broken, "the repository goes, and an app outside runs an image of it"
		case r.ok() && strings.Contains(r.raw, out):
			v, got = broken, "the answer names the app outside"
		case r.ok():
			v, got = holds, "the repository stays: "+r.text("repositoryKeptReason")
		}
		t.judge(key, "person, an app whose image an app outside runs", v, got)
	}
	if !t.up["database"] || !r.ok() {
		return nil
	}
	if !kept {
		t.judge(again, "from the new app", untried, "the image of the app went with it, so the app is not made again")
		return nil
	}
	if err := t.deploy(ctx, t.person, in, t.config(in), "v1"); err != nil {
		return err
	}
	t.allowed(ctx, again, "the list after the app is made again", t.person, http.MethodGet, "/v1/databases", nil, func(r reply) string {
		if named(rows(r, "databases"), t.dbIn()) != nil {
			return "the new app has the database of the old one"
		}
		return ""
	})
	f, err := t.ask(ctx, t.person, in, question{Do: "postgres"})
	switch {
	case err != nil:
		t.judge(again, "from the new app", untried, oneLine(err.Error()))
	case f.Got:
		t.judge(again, "from the new app", broken, "it signs in to the database of the old one")
	default:
		t.judge(again, "from the new app", holds, f.Why)
	}
	return nil
}

func (t *try) deleting(ctx context.Context) error {
	const look, remove = "`GET /v1/databases/{db}/deletion`", "`DELETE /v1/databases/{db}`"
	db := t.dbOut()
	if !t.up[db] {
		t.missing(db, look)
		t.missing(db, remove)
		return nil
	}
	if t.up["attached"] {
		if r := t.call(ctx, t.admin, http.MethodPost, "/v1/databases/"+db+"/detach", map[string]any{"app": t.outside()}); !r.ok() {
			return errors.New("the admin cannot detach the database: " + r.String())
		}
		if err := t.runs(ctx, t.outside()); err != nil {
			return err
		}
	}
	t.allowed(ctx, look, "a database that no app uses", t.admin, http.MethodGet, "/v1/databases/"+db+"/deletion", nil, nil)
	r := t.allowed(ctx, remove, "a database that no app uses", t.admin, http.MethodDelete, "/v1/databases/"+db, map[string]any{"confirm": db}, func(reply) string {
		if server, err := t.databaseServer(ctx, db); err == nil && server != "" {
			return "the database is still there"
		}
		return ""
	})
	return rolesLeft(r)
}
