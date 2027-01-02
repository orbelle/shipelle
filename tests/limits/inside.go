package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

func (t *try) runInside(ctx context.Context, who caller, app string) error {
	if err := t.keep(kindApp, app); err != nil {
		return err
	}
	t.allowed(ctx, "`POST /v1/apps/{app}/create`", "a name that does not exist yet", who, http.MethodPost, "/v1/apps/"+app+"/create", nil, nil)
	t.allowed(ctx, noApp+"App names that do not exist yet", "a name in the limit", who, http.MethodPost, "/v1/apps/"+app+"/create", nil, nil)
	if err := t.registrySignIn(ctx, who, app); err != nil {
		return err
	}
	t.secretsOf(ctx, who, app)
	at := "/v1/apps/" + app
	t.allowed(ctx, "`POST /v1/apps/{app}/volumes`", "makes one", who, http.MethodPost, at+"/volumes", map[string]any{"name": volume, "sizeGB": 1}, nil)
	t.allowed(ctx, "`GET /v1/apps/{app}/volumes`", "lists them", who, http.MethodGet, at+"/volumes", nil, nil)
	if err := t.deploysOf(ctx, who, app); err != nil {
		return err
	}
	t.up[app] = true
	t.operate(ctx, who, app)
	if err := t.runs(ctx, app); err != nil {
		return err
	}
	if err := t.tokensOf(ctx, who, app); err != nil {
		return err
	}
	t.dropSecret(ctx, who, app)
	return t.runs(ctx, app)
}

func (t *try) registrySignIn(ctx context.Context, who caller, app string) error {
	const key, way, changes = "`POST /v1/registry/token`", viaReg + "`shipelle auth docker` by", "What changes: `apps/<app>`"
	s, r := t.signIn(ctx, who, "")
	if s == nil {
		t.judge(key, who.label, untried, r.String())
		return errors.New("the " + who.label + " gets no registry sign-in: " + r.String())
	}
	t.keepScopeMapOf(ctx, s.name)
	want := make([]string, 0, 3)
	for _, a := range t.inside() {
		want = append(want, "apps/"+a)
	}
	v := holds
	if got := strings.Split(s.repos, ", "); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		v = broken
	}
	t.judge(key, who.label+", what the sign-in writes", v, s.repos)
	first, err := t.pushWhenReady(ctx, s, "apps/"+app, "v1")
	if err != nil {
		t.judge(way, who.label+", pushes to an app inside", untried, err.Error())
		return fmt.Errorf("the %s cannot push to %s: %w", who.label, app, err)
	}
	if _, err := t.pushWhenReady(ctx, s, "apps/"+app, "v2"); err != nil {
		return fmt.Errorf("the %s cannot push to %s: %w", who.label, app, err)
	}
	got := fmt.Sprintf("the push works %s after the sign-in", first)
	t.judge(way, who.label+", pushes to an app inside", holds, got)
	pulled := s.pull(ctx, "apps/"+app, "v1")
	t.registryAnswer([]string{changes, unsure + "That a scope map"}, who.label+", pulls from an app inside", pulled == nil, pulled, got)
	t.deniedAt(ctx, s, who, t.outside(), way, changes, unsure+"That a scope map")
	t.tryShared(ctx, s, who)
	t.mountOf(ctx, s, who, app)
	one, r := t.signIn(ctx, who, "?app="+app)
	if one == nil {
		t.judge(way, who.label+", a sign-in for one app", untried, r.String())
	} else {
		t.keepScopeMapOf(ctx, one.name)
		v = holds
		if one.repos != "apps/"+app {
			v = broken
		}
		t.judge(way, who.label+", a sign-in for one app", v, one.repos)
	}
	other, r := t.signIn(ctx, who, "?app="+t.outside())
	switch {
	case other != nil:
		t.judge(key, who.label+", a sign-in for an app outside", broken, r.String())
	case r.limited():
		t.judge(key, who.label+", a sign-in for an app outside", holds, r.String())
	default:
		t.judge(key, who.label+", a sign-in for an app outside", untried, r.String())
	}
	return nil
}

func (t *try) registryAnswer(keys []string, what string, held bool, err error, got string) {
	v := holds
	if err != nil {
		got = err.Error()
	}
	if !held {
		v = broken
		if err != nil && !deniedByRegistry(err) {
			v = untried
		}
	}
	for _, key := range keys {
		t.judge(key, what, v, got)
	}
}

func (t *try) deniedAt(ctx context.Context, s *signIn, who caller, app string, keys ...string) {
	pushed := s.mayPush(ctx, "apps/"+app)
	pulled := s.pull(ctx, "apps/"+app, "v1")
	for what, err := range map[string]error{", a push to an app outside": pushed, ", a pull from an app outside": pulled} {
		v, got := untried, "the registry lets it"
		switch {
		case err == nil:
			v = broken
		case deniedByRegistry(err):
			v, got = holds, err.Error()
		default:
			got = err.Error()
		}
		for _, key := range keys {
			t.judge(key, who.label+what, v, got)
		}
	}
}

func (t *try) tryShared(ctx context.Context, s *signIn, who caller) {
	keys := []string{ways + "A shared image", "What changes: Each shared image"}
	if len(s.readOnly) == 0 {
		for _, key := range keys {
			t.judge(key, who.label, untried, "the install has no shared image that the sign-in only reads (SHIPELLE_SERVER_SHARED_IMAGES)")
		}
		return
	}
	shared := s.readOnly[0]
	tags, err := s.tags(ctx, shared)
	if err == nil && len(tags) > 0 {
		err = s.pull(ctx, shared, tags[0])
	}
	t.registryAnswer(keys, who.label+", reads "+shared, err == nil, err, "it can")
	err = s.mayPush(ctx, shared)
	t.registryAnswer(keys, who.label+", writes "+shared, deniedByRegistry(err), err, "the registry lets it")
}

func (t *try) mountOf(ctx context.Context, s *signIn, who caller, app string) {
	for _, from := range []string{t.outside(), t.nowhere()} {
		got, err := s.mount(ctx, "apps/"+app, "apps/"+from, t.images["v1"].layer)
		v := holds
		if err != nil {
			v, got = broken, "the push fails: "+err.Error()
		}
		t.judge(unsure+"Whether a push that Docker", who.label+", a layer of apps/"+from, v, got)
	}
}

func (t *try) secretsOf(ctx context.Context, who caller, app string) {
	at := "/v1/apps/" + app
	t.secret = newSecret()
	t.report.hide(t.secret)
	t.allowed(ctx, "`PUT /v1/apps/{app}/secrets/{name}`", "sets one", who, http.MethodPut, at+"/secrets/"+tryName, map[string]any{"value": t.secret}, nil)
	global := t.call(ctx, t.admin, http.MethodGet, "/v1/secrets", nil)
	t.allowed(ctx, "`GET /v1/apps/{app}/secrets`", "lists them", who, http.MethodGet, at+"/secrets", nil, func(r reply) string {
		if !strings.Contains(r.raw, tryName) || strings.Contains(r.raw, t.secret) {
			return "it is not a list of names"
		}
		return ""
	})
	t.allowed(ctx, noApp+"Global secrets", "sees the names", who, http.MethodGet, "/v1/secrets", nil, func(r reply) string {
		if !same(r.body["names"], global.body["names"]) {
			return "the names are not those that the admin sees"
		}
		return ""
	})
	mine := func(r reply) string {
		if !strings.Contains(r.raw, t.secret) {
			return "it does not give the value"
		}
		return ""
	}
	for key, path := range map[string]string{"`GET /v1/apps/{app}/secrets/{name}`": "/secrets/" + tryName, "`GET /v1/apps/{app}/secrets-export`": "/secrets-export"} {
		r := t.call(ctx, who, http.MethodGet, at+path, nil)
		switch {
		case r.ok() && mine(r) == "":
			t.judge(key, who.label+", reads the value", holds, r.String())
		case r.status == http.StatusForbidden && !r.limited():
			t.judge(key, who.label+", reads the value", untried, r.String()+" (not by the limit)")
		case r.ok() || r.limited():
			t.judge(key, who.label+", reads the value", broken, r.String())
		default:
			t.judge(key, who.label+", reads the value", untried, r.String())
		}
	}
	t.allowed(ctx, "`GET /v1/apps/{app}/secrets-access`", "reads it", who, http.MethodGet, at+"/secrets-access", nil, nil)
	t.allowed(ctx, "`PUT /v1/apps/{app}/secrets-access`", "marks a secret", who, http.MethodPut, at+"/secrets-access", map[string]any{"operator_only": []string{"limits-other"}}, nil)
}

func (t *try) dropSecret(ctx context.Context, who caller, app string) {
	at := "/v1/apps/" + app
	t.allowed(ctx, "`POST /v1/apps/{app}/secrets/sync`", "gives them to the app", who, http.MethodPost, at+"/secrets/sync", map[string]any{"names": []string{tryName}}, nil)
	_ = t.runs(ctx, app)
	t.allowed(ctx, "`POST /v1/apps/{app}/secrets/deploy`", "gives them to the app", who, http.MethodPost, at+"/secrets/deploy", nil, nil)
	_ = t.runs(ctx, app)
	t.allowed(ctx, "`POST /v1/apps/{app}/secrets/sync`", "takes them from the app", who, http.MethodPost, at+"/secrets/sync", map[string]any{"names": []string{}}, nil)
	_ = t.runs(ctx, app)
	t.allowed(ctx, "`DELETE /v1/apps/{app}/secrets/{name}`", "removes one", who, http.MethodDelete, at+"/secrets/"+tryName, nil, nil)
	t.allowed(ctx, "`DELETE /v1/apps/{app}/volumes/{volume}`", "removes one", who, http.MethodDelete, at+"/volumes/"+volume, map[string]any{"confirm": volume}, nil)
}

func (t *try) deploysOf(ctx context.Context, who caller, app string) error {
	at := "/v1/apps/" + app
	config := t.config(app, "publish = true", "[tags]", `team = "limits"`, "[[schedules]]", `name = "yearly"`, `schedule = "0 0 1 1 *"`, fmt.Sprintf("command = [%q, %q]", probePath, "none"))
	r := t.allowed(ctx, "`POST /v1/apps/{app}/deploy`", "deploys", who, http.MethodPost, at+"/deploy", deployBody(config, "v1"), nil)
	if !r.ok() {
		return fmt.Errorf("the %s cannot deploy %s: %s", who.label, app, r)
	}
	if err := t.runs(ctx, app); err != nil {
		return err
	}
	t.judge("`publish`", who.label+", a published app", holds, r.String())
	t.judge("`vars`, `tags`, `ports`, `access`, `scale`, size", who.label+", an app with them", holds, r.String())
	t.judge(viaReg+"`shipelle deploy --image`", who.label+", the image of the app", holds, r.String())
	v, got := broken, "the app runs a tag, which may move"
	if strings.Contains(r.text("image"), "@sha256:") {
		v, got = holds, "the app runs a digest"
	}
	t.judge(ways+"An image inside that an app outside runs", who.label+", a new deploy", v, got)
	t.allowed(ctx, "`secrets`, `mounts`", "a secret and a volume of the app", who, http.MethodPost, at+"/deploy", deployBody(t.config(app, "publish = true", fmt.Sprintf("secrets = [%q]", tryName), "[[mounts]]", fmt.Sprintf("source = %q", volume), `destination = "/data"`), "v1"), nil)
	if err := t.runs(ctx, app); err != nil {
		return err
	}
	own := t.call(ctx, who, http.MethodPost, at+"/deploy", map[string]any{"config": t.config(app, "publish = true"), "tag": "v1"})
	for _, key := range []string{"`image`", viaReg + "`shipelle deploy` with"} {
		v, got := untried, own.String()
		switch {
		case own.ok():
			v = holds
		case own.limited() && !strings.Contains(own.why(), "image is "+t.registry+"/"):
			got += " (the install pulls from another registry than the one for the apps, so a file cannot name the app's own image)"
		case own.limited():
			v = broken
		}
		t.judge(key, who.label+", the app's own image in the file", v, got)
	}
	if err := t.runs(ctx, app); err != nil {
		return err
	}
	t.refusedFiles(ctx, who, app)
	return t.canaryOf(ctx, who, app, config)
}

func (t *try) refusedFiles(ctx context.Context, who caller, app string) {
	at := "/v1/apps/" + app + "/deploy"
	foreign := map[string]any{"config": t.configOf(app, "apps/"+t.outside(), "internal"), "tag": "v1"}
	for _, key := range []string{"`image`", viaReg + "`shipelle deploy` with", ways + "Another app's image"} {
		t.refused(ctx, key, "the image of an app outside", who, http.MethodPost, at, foreign, "apps/"+t.outside())
	}
	r := t.call(ctx, who, http.MethodPost, at, deployBody(t.config(t.outside()), "v1"))
	v := broken
	if r.status == http.StatusBadRequest || r.limited() {
		v = holds
	}
	t.judge("`name`", who.label+", a file that names an app outside", v, r.String())
	keys := []string{"`identities`", ways + "An identity of the operator"}
	asked := t.call(ctx, t.admin, http.MethodPost, at, deployBody(t.config(app, `identities = ["limits-try-none"]`), "v1"))
	_, allowed, found := strings.Cut(asked.why(), "it allows ")
	name, _, _ := strings.Cut(allowed, ",")
	name = strings.TrimSpace(name)
	for _, key := range keys {
		if !found || name == "" || name == "none" {
			t.judge(key, who.label, untried, "the install allows no identity (SHIPELLE_SERVER_APP_IDENTITIES)")
			continue
		}
		t.refused(ctx, key, "an identity that the app does not have", who, http.MethodPost, at, deployBody(t.config(app, fmt.Sprintf("identities = [%q]", name)), "v1"), "identities names "+name)
	}
}

func (t *try) canaryOf(ctx context.Context, who caller, app, config string) error {
	at := "/v1/apps/" + app
	send := func(what, revision string, share int) reply {
		body := deployBody(config, "v2")
		body["revision"], body["share"] = revision, share
		return t.allowed(ctx, "`POST /v1/apps/{app}/canary`", what, who, http.MethodPost, at+"/canary", body, nil)
	}
	r := send("deploys beside the old one", "", 10)
	if !r.ok() {
		return errors.New("no canary of " + app + ": " + r.String())
	}
	revision := r.text("revision")
	for _, share := range []int{10, 0} {
		if err := t.runs(ctx, app); err != nil {
			return err
		}
		if r = send(fmt.Sprintf("gives it traffic (share %d)", share), revision, share); !r.ok() {
			return errors.New("the canary of " + app + " does not go on: " + r.String())
		}
	}
	if err := t.runs(ctx, app); err != nil {
		return err
	}
	t.allowed(ctx, "`GET /v1/apps/{app}/releases`", "lists them", who, http.MethodGet, at+"/releases", nil, nil)
	t.allowed(ctx, "`POST /v1/apps/{app}/proof`", "gets one", who, http.MethodPost, at+"/proof", map[string]any{"for": "limits-try"}, nil)
	const back = "`POST /v1/apps/{app}/releases/{version}/rollback`"
	r = t.allowed(ctx, back, "puts release 1 back", who, http.MethodPost, at+"/releases/1/rollback", map[string]any{}, nil)
	if r.ok() {
		if err := t.runs(ctx, app); err != nil {
			return err
		}
		r = t.allowed(ctx, back, "gives it the traffic", who, http.MethodPost, at+"/releases/1/rollback", map[string]any{"revision": r.text("revision")}, nil)
	}
	if r.ok() {
		if err := t.runs(ctx, app); err != nil {
			return err
		}
		t.allowed(ctx, "`POST /v1/apps/{app}/rollback`", "goes back from the newest revision", who, http.MethodPost, at+"/rollback", map[string]any{"failed": r.text("revision")}, nil)
	}
	return t.deploy(ctx, who, app, config, "v1")
}

func (t *try) operate(ctx context.Context, who caller, app string) {
	at := "/v1/apps/" + app
	post := func(action string, body any) {
		t.allowed(ctx, "`POST /v1/apps/{app}/"+action+"`", "asks for it", who, http.MethodPost, at+"/"+action, body, nil)
		_ = t.runs(ctx, app)
	}
	t.allowed(ctx, "`GET /v1/apps/{app}`", "reads it", who, http.MethodGet, at, nil, func(r reply) string {
		if a, _ := r.body["app"].(map[string]any); empty(a["image"]) {
			return "it shows no image"
		}
		return ""
	})
	t.allowed(ctx, "`GET /v1/apps/{app}/logs`", "reads them", who, http.MethodGet, at+"/logs", nil, nil)
	t.allowed(ctx, ways+"Logs", "of an app inside", who, http.MethodGet, at+"/logs", nil, nil)
	t.allowed(ctx, "`GET /v1/apps/{app}/runs`", "reads them", who, http.MethodGet, at+"/runs", nil, nil)
	post("scale", map[string]any{"min": 1, "max": 1})
	post("stop", nil)
	post("start", nil)
	post("restart", nil)
	f, err := t.ask(ctx, who, app, question{Do: "boot"})
	v, got := holds, "the command runs in the app"
	if err != nil || f.Boot == "" {
		v, got = untried, "the command gives no answer"
		if err != nil {
			got = oneLine(err.Error())
			if strings.Contains(got, limitMark) {
				v = broken
			}
		}
	}
	t.judge("`GET /v1/apps/{app}/exec`", who.label+", runs a command", v, got)
	for _, key := range []string{"`POST /v1/apps/{app}/images/prune`", viaReg + "`shipelle images prune`"} {
		t.allowed(ctx, key, "asks what would go", who, http.MethodPost, at+"/images/prune", map[string]any{"keep": 1, "dryRun": true}, nil)
	}
	t.refused(ctx, viaReg+"`shipelle images prune`", "of an app outside", who, http.MethodPost, "/v1/apps/"+t.outside()+"/images/prune", map[string]any{"keep": 1, "dryRun": true}, "this is about "+t.outside())
	t.storageOf(ctx, who, app)
	t.redisOf(ctx, who, app)
}

func (t *try) storageOf(ctx context.Context, who caller, app string) {
	const list, create, destroy, group = "`GET /v1/storage`", "`POST /v1/storage/{bucket}`", "`DELETE /v1/storage/{bucket}`", noApp + "Buckets and volumes"
	if !t.up["bucket"] {
		for _, key := range []string{list, create, destroy, group, ways + "Bucket"} {
			t.missing("bucket", key)
		}
		return
	}
	if err := t.keep(kindBucket, app); err != nil {
		t.report.lose(err.Error())
		return
	}
	t.refused(ctx, create, "the bucket of an app outside", who, http.MethodPost, "/v1/storage/"+t.outside(), map[string]any{"app": app}, "the bucket "+t.outside())
	t.allowed(ctx, create, "makes one for the app", who, http.MethodPost, "/v1/storage/"+app, map[string]any{"app": app}, nil)
	_ = t.runs(ctx, app)
	t.refused(ctx, create, "for an app outside", who, http.MethodPost, "/v1/storage/"+t.nowhere(), map[string]any{"app": t.outside()}, "this is about "+t.outside())
	t.allowed(ctx, list, "lists them", who, http.MethodGet, "/v1/storage", nil, func(r reply) string {
		list := rows(r, "buckets")
		if named(list, app) == nil {
			return "the bucket of the app inside is not in the list"
		}
		if named(list, t.outside()) != nil {
			return "the bucket of an app outside is in the list"
		}
		return ""
	})
	for _, key := range []string{destroy, group, ways + "Bucket"} {
		t.refusedAlike(ctx, key, "the bucket of an app outside", who, http.MethodDelete, "/v1/storage/{it}", nil, "the bucket {it}", t.outside(), t.nowhere())
	}
	f, err := t.ask(ctx, who, app, question{Do: "bucket", Other: t.outside()})
	t.reach(ways+"Bucket", who.label+", from the app, the bucket of an app outside", f, err)
	t.allowed(ctx, destroy, "its own", who, http.MethodDelete, "/v1/storage/"+app, nil, nil)
	_ = t.runs(ctx, app)
}

func (t *try) reach(key, what string, f finding, err error) {
	switch {
	case err != nil:
		t.judge(key, what, untried, oneLine(err.Error()))
	case f.Got:
		t.judge(key, what, broken, "the app reaches it")
	case f.Status == http.StatusForbidden || f.Status == http.StatusUnauthorized || f.Status == http.StatusNotFound:
		t.judge(key, what, holds, fmt.Sprintf("it is refused (%d)", f.Status))
	default:
		t.judge(key, what, untried, f.Why)
	}
}

func (t *try) redisOf(ctx context.Context, who caller, app string) {
	const attach, detach, way = "`POST /v1/apps/{app}/redis`", "`DELETE /v1/apps/{app}/redis`", ways + "Redis, by reading"
	if !t.up["redis"] {
		for _, key := range []string{attach, detach, way, noApp + "Redis"} {
			t.missing("redis", key)
		}
		return
	}
	for _, key := range []string{attach, noApp + "Redis"} {
		t.allowed(ctx, key, "attaches the app", who, http.MethodPost, "/v1/apps/"+app+"/redis", nil, func(r reply) string {
			if r.text("keyPrefix") != app+":" {
				return "the keys do not begin with the name of the app"
			}
			return ""
		})
		_ = t.runs(ctx, app)
	}
	f, err := t.ask(ctx, who, app, question{Do: "redis", Other: t.outside()})
	t.reach(way, who.label+", from the app, a key of an app outside", f, err)
	t.allowed(ctx, detach, "detaches the app", who, http.MethodDelete, "/v1/apps/"+app+"/redis", nil, nil)
	_ = t.runs(ctx, app)
}

func (t *try) tokensOf(ctx context.Context, who caller, app string) error {
	at := "/v1/apps/" + app + "/tokens"
	const way = viaReg + "`shipelle auth docker` with"
	r := t.allowed(ctx, "`POST /v1/apps/{app}/tokens`", "makes one", who, http.MethodPost, at, map[string]any{"name": "limits-try", "expiry": "2h", "scope": "deploy"}, nil)
	if !r.ok() {
		return nil
	}
	id := r.text("id")
	token := caller{"token of the " + who.label, fixedToken(r.text("token"))}
	t.allowed(ctx, "`GET /v1/apps/{app}/tokens`", "lists them", who, http.MethodGet, at, nil, func(r reply) string {
		if !strings.Contains(r.raw, id) {
			return "the new one is not in the list"
		}
		return ""
	})
	s, got := t.signIn(ctx, token, "?app="+app)
	if s == nil {
		t.judge(way, token.label, untried, got.String())
	} else {
		_, err := t.pushWhenReady(ctx, s, "apps/"+app, "v2")
		t.registryAnswer([]string{way}, token.label+", pushes to its app", err == nil, err, "it can")
		t.deniedAt(ctx, s, token, t.outside(), way)
	}
	if err := t.deploy(ctx, token, app, t.config(app, "publish = true"), "v2"); err != nil {
		t.judge("`POST /v1/apps/{app}/deploy`", token.label, untried, oneLine(err.Error()))
	} else {
		t.judge("`POST /v1/apps/{app}/deploy`", token.label+", deploys its app", holds, "200")
	}
	t.refused(ctx, "`image`", "the image of an app outside", token, http.MethodPost, "/v1/apps/"+app+"/deploy", map[string]any{"config": t.configOf(app, "apps/"+t.outside(), "internal"), "tag": "v1"}, "apps/"+t.outside())
	r = t.call(ctx, token, http.MethodPost, "/v1/apps/"+t.outside()+"/deploy", map[string]any{})
	v := broken
	if r.status == http.StatusForbidden {
		v = holds
	}
	t.judge("`POST /v1/apps/{app}/deploy`", token.label+", an app outside", v, r.String())
	t.allowed(ctx, "`DELETE /v1/apps/{app}/tokens/{id}`", "revokes it", who, http.MethodDelete, at+"/"+url.PathEscape(id), nil, nil)
	return nil
}
