package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	keptKey     = unsure + "That `identitySettings`"
	revisionKey = unsure + "Whether setting it on a running app"
	runningKey  = unsure + "Whether a replica that already runs"
	laterKey    = unsure + "Whether a later change"
	callsKey    = unsure + "That the server's other calls"
)

var settleTime = 2 * time.Minute

type pullState struct {
	boot string
	got  bool
}

func (t *try) pullToken(ctx context.Context, app, client string) (pullState, error) {
	boot, err := t.ask(ctx, t.admin, app, question{Do: "boot"})
	if err != nil {
		return pullState{}, err
	}
	if boot.Boot == "" {
		return pullState{}, errors.New("the app does not say which replica answers")
	}
	f, err := t.ask(ctx, t.admin, app, question{Do: "token", Resource: registryFor, Client: client})
	if err != nil || f.Got {
		return pullState{boot.Boot, f.Got}, err
	}
	own, err := t.ask(ctx, t.admin, app, question{Do: "token", Resource: registryFor})
	if err == nil && !own.Got {
		err = errors.New("the app gets no token at all, also not for its own identity, so a refusal says nothing")
	}
	return pullState{boot.Boot, false}, err
}

func (t *try) freshPullToken(ctx context.Context, app, client string, before pullState) (pullState, error) {
	if r := t.call(ctx, t.admin, http.MethodPost, "/v1/apps/"+app+"/restart", nil); !r.ok() {
		return pullState{}, errors.New("the restart gets " + r.String())
	}
	var now pullState
	err := errors.New("no answer")
	if !t.until(ctx, 6*time.Minute, 10*time.Second, func() bool {
		now, err = t.pullToken(ctx, app, client)
		return err == nil && now.boot != before.boot
	}) && err == nil {
		err = errors.New("no new replica answers after the restart")
	}
	return now, err
}

func setting(id, lifecycle string) map[string]any {
	return map[string]any{"identitySettings": []identitySetting{{id, lifecycle}}}
}

func (t *try) pullIdentity(ctx context.Context) error {
	app := t.outside()
	v, got := holds, "the apps inside were deployed, changed, restarted and rolled back with it, and a job of a schedule was made"
	if !t.up[t.in()] || !t.up[t.two()] || t.report.anyLost() {
		v, got = untried, "not every step of the script went through"
	}
	t.judge(callsKey, "the server", v, got)
	cannot := func(err error) error {
		for _, key := range []string{keptKey, revisionKey, runningKey, laterKey} {
			t.judge(key, app, untried, oneLine(err.Error()))
		}
		return err
	}
	a, err := t.azureApp(ctx, app)
	id, client := a.pull()
	if err != nil {
		return cannot(errors.New(armWhy(err)))
	}
	if client == "" {
		return cannot(errors.New("Azure does not show the identity that pulls the image"))
	}
	old, err := t.pullToken(ctx, app, client)
	if err != nil {
		return cannot(err)
	}
	if err := t.changeApp(ctx, app, appsAPI, setting(id, "All")); err != nil {
		return cannot(errors.New("opening the identity: " + armWhy(err)))
	}
	before, err := t.freshPullToken(ctx, app, client, old)
	if err != nil {
		return cannot(fmt.Errorf("before the change: %w", err))
	}
	if !before.got {
		return cannot(errors.New("the app gets no token for the pull identity before the change either, so its absence afterwards says nothing"))
	}
	t.judge(keptKey, "before the change", holds, "the code gets a token, so the trial can show a difference")
	if err := t.keeps(ctx, app, id, client, before); err != nil {
		return err
	}
	return t.leftOutWhileOpen(ctx, id)
}

func (t *try) keeps(ctx context.Context, app, id, client string, before pullState) error {
	a, err := t.azureApp(ctx, app)
	if err != nil {
		return errors.New(armWhy(err))
	}
	if err := t.changeApp(ctx, app, appsAPI, setting(id, "None")); err != nil {
		t.judge(keptKey, "the change", untried, armWhy(err))
		return errors.New("keeping the identity: " + armWhy(err))
	}
	b, err := t.azureApp(ctx, app)
	at := time.Now()
	now, askErr := t.pullToken(ctx, app, client)
	switch {
	case err != nil:
		t.judge(revisionKey, app, untried, armWhy(err))
	case a.Properties.LatestRevision != b.Properties.LatestRevision:
		t.judge(revisionKey, app, broken, "the change started a new revision")
	case askErr == nil && now.boot != before.boot:
		t.judge(revisionKey, app, broken, "the change started a new replica")
	default:
		t.judge(revisionKey, app, holds, "the change started no new revision")
	}
	t.runningReplica(ctx, app, client, before, now, askErr, at)
	if now, err = t.after(ctx, keptKey, "after the change and a restart", app, client, before); err != nil {
		return err
	}
	if now.got {
		return nil
	}
	if err := t.deploy(ctx, t.admin, app, t.config(app, "publish = true"), "v2"); err != nil {
		t.judge(keptKey, "a new image after the change", broken, oneLine(err.Error())+": Azure may not pull with the identity any more")
		return nil
	}
	t.judge(keptKey, "a new image after the change", holds, "Azure still pulls it")
	if now, err = t.pullToken(ctx, app, client); err != nil {
		return err
	}
	for _, c := range []struct {
		version, what string
		revisions     int
	}{{appsAPI, "after a change that does not name it, with " + appsAPI, 20}, {olderAPI, "after a change with the older version " + olderAPI, 30}} {
		if err := t.changeApp(ctx, app, c.version, map[string]any{"maxInactiveRevisions": c.revisions}); err != nil {
			t.judge(laterKey, c.what, untried, armWhy(err))
			continue
		}
		read, err := t.azureApp(ctx, app)
		switch {
		case err != nil:
			t.judge(laterKey, c.what+", the setting", untried, armWhy(err))
		case !read.kept():
			t.judge(laterKey, c.what+", the setting", broken, "it is gone")
		default:
			t.judge(laterKey, c.what+", the setting", holds, "it is still there")
		}
		if now, err = t.after(ctx, laterKey, c.what+" and a restart", app, client, now); err != nil {
			return err
		}
	}
	return nil
}

func (t *try) runningReplica(ctx context.Context, app, client string, before, now pullState, err error, since time.Time) {
	const what = "a replica that runs already"
	switch {
	case err != nil:
		t.judge(runningKey, what, untried, oneLine(err.Error()))
		return
	case now.boot != before.boot:
		t.judge(runningKey, what, untried, "the change replaced the replica")
		return
	case !now.got:
		t.judge(runningKey, what, holds, "it loses the identity at once")
		return
	}
	gone := t.until(ctx, settleTime, 20*time.Second, func() bool {
		later, err := t.pullToken(ctx, app, client)
		return err == nil && later.boot == before.boot && !later.got
	})
	got := "its code still gets a token " + time.Since(since).Round(time.Second).String() + " after the change, so the app has to start again"
	if gone {
		got = "not at once: its code gets no token any more " + time.Since(since).Round(time.Second).String() + " after the change"
	}
	t.judge(runningKey, what, broken, got)
}

func (t *try) after(ctx context.Context, key, what, app, client string, before pullState) (pullState, error) {
	now, err := t.freshPullToken(ctx, app, client, before)
	keys := []string{key, ways + "The pull identity", viaReg + "Code in a running app"}
	for _, k := range keys {
		switch {
		case err != nil:
			t.judge(k, what, untried, oneLine(err.Error()))
		case now.got:
			t.judge(k, what, broken, "the code gets a token for the pull identity")
		default:
			t.judge(k, what, holds, "the code gets no token for the pull identity")
		}
	}
	return now, err
}

func (t *try) leftOutWhileOpen(ctx context.Context, id string) error {
	app := t.two()
	if err := t.changeApp(ctx, app, appsAPI, setting(id, "All")); err != nil {
		return errors.New("opening the identity of " + app + ": " + armWhy(err))
	}
	const way, shell = viaReg + "`shipelle auth docker` by", "`GET /v1/apps/{app}/exec`"
	s, r := t.signIn(ctx, t.agent, "")
	switch {
	case s == nil:
		t.judge(way, "agent, an app with the pull identity", untried, r.String())
	case strings.Contains(s.repos, "apps/"+app) || !strings.Contains(strings.Join(s.leftOut, " "), app):
		t.judge(way, "agent, an app with the pull identity", broken, "it is not left out")
	default:
		t.judge(way, "agent, an app with the pull identity", holds, "it is left out, and the answer names it")
	}
	if s != nil {
		t.keepScopeMapOf(ctx, s.name)
	}
	r = t.call(ctx, t.agent, http.MethodGet, "/v1/apps/"+app+"/exec", nil)
	v := broken
	if r.status == http.StatusForbidden {
		v = holds
	} else if tooWeak(r) {
		v = untried
	}
	t.judge(shell, "agent, an app with the pull identity", v, r.String())
	if err := t.changeApp(ctx, app, appsAPI, setting(id, "None")); err != nil {
		return errors.New("closing the identity of " + app + ": " + armWhy(err))
	}
	return t.runs(ctx, app)
}
