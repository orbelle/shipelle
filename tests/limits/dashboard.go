package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const sessionCookie = "shipelle_session"

var formKey = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

type page struct {
	status int
	text   string
	err    error
}

func (p page) String() string {
	if p.err != nil {
		return "no answer"
	}
	return fmt.Sprint(p.status)
}

func (t *try) visit(ctx context.Context, session, method, path string, form url.Values) page {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, t.server+path, strings.NewReader(form.Encode()))
	if err != nil {
		return page{err: err}
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", t.server)
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return page{err: err}
	}
	defer resp.Body.Close()
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return page{status: resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return page{resp.StatusCode, string(b), err}
}

func (t *try) shows(key, what string, p page, wrong string) {
	v, got := holds, p.String()
	switch {
	case strings.Contains(p.text, limitMark):
		v, got = broken, got+", refused by the limit"
	case p.err != nil || p.status >= 400:
		v = untried
	case wrong != "":
		v, got = broken, got+", but "+wrong
	}
	t.judge(key, "person, "+what, v, got)
}

func (t *try) hides(key, what string, p page) {
	v := broken
	switch {
	case p.status == http.StatusForbidden && strings.Contains(p.text, limitMark):
		v = holds
	case p.err != nil || p.status == http.StatusUnauthorized || p.status == http.StatusSeeOther && strings.Contains(p.text, "/login") || p.status >= 502:
		v = untried
	}
	t.judge(key, "person, "+what, v, p.String())
}

func (t *try) dashboard(ctx context.Context) error {
	get := func(session, path string) page { return t.visit(ctx, session, http.MethodGet, path, nil) }
	t.shows("`GET /login`", "without a session", get("", "/login"), "")
	t.shows("`GET /signed-out`", "without a session", get("", "/signed-out"), "")
	t.shows("`GET /static/{file}`", "without a session", get("", "/static/site.css"), "")
	home := get(t.session, "/")
	me := t.call(ctx, t.person, http.MethodGet, "/v1/me", nil).text("name")
	why := ""
	switch {
	case t.session == "":
		why = sessionVar + " is not set to the cookie " + sessionCookie + " of the limited person"
	case home.err != nil || home.status != http.StatusOK || me == "" || !strings.Contains(home.text, me):
		why = "the cookie in " + sessionVar + " does not sign the limited person in to the dashboard"
	}
	csrf := formKey.FindStringSubmatch(home.text)
	if why == "" && csrf == nil {
		why = "the dashboard shows no form"
	}
	if why != "" {
		for _, r := range t.report.rows {
			if r.section == "Every action of the dashboard" && len(t.report.got[r]) == 0 {
				t.judge(r.cell, "person", untried, why)
			}
		}
		return nil
	}
	post := func(path string, form url.Values) page {
		form.Set("csrf", csrf[1])
		return t.visit(ctx, t.session, http.MethodPost, path, form)
	}
	in, out := "/apps/"+t.in(), "/apps/"+t.outside()
	wrong := ""
	if !strings.Contains(home.text, t.outside()) || strings.Contains(home.text, `href="`+out+`"`) || !strings.Contains(home.text, `href="`+in+`"`) {
		wrong = "the list does not have the app inside with a link and the app outside without one"
	}
	t.shows("`GET /{$}`", "the list", home, wrong)
	for key, path := range map[string]string{"`GET /apps/{app}`": "", "`GET /apps/{app}/logs`": "/logs", "`GET /apps/{app}/load`": "/load"} {
		t.shows(key, "an app inside", get(t.session, in+path), "")
		t.hides(key, "an app outside", get(t.session, out+path))
	}
	t.dashSources(ctx, func() page {
		post("/refresh", url.Values{})
		return get(t.session, "/data-sources")
	})
	t.hides("`POST /apps/{app}/{action}`", "an app outside", post(out+"/start", url.Values{}))
	t.shows("`POST /apps/{app}/{action}`", "an app inside", post(in+"/restart", url.Values{"confirm": {t.in()}}), "")
	t.hides("`POST /apps/{app}/secrets-access`", "an app outside", post(out+"/secrets-access", url.Values{"default": {"all"}}))
	t.shows("`POST /apps/{app}/secrets-access`", "an app inside", post(in+"/secrets-access", url.Values{"default": {"all"}}), "")
	t.shows("`GET /settings`", "the page", get(t.session, "/settings"), "")
	if err := t.dashSettings(ctx, post); err != nil {
		return err
	}
	t.shows("`GET /events`", "the stream", get(t.session, "/events"), "")
	t.shows("`POST /refresh`", "the button", post("/refresh", url.Values{}), "")
	t.shows("`GET /install`", "the page", get(t.session, "/install"), "")
	t.shows("`GET /landing`", "the page", get(t.session, "/landing"), "")
	t.shows("`POST /logout`", "which ends the session of the cookie", post("/logout", url.Values{}), "")
	return t.runs(ctx, t.in())
}

func (t *try) dashSources(ctx context.Context, read func() page) {
	const key = "`GET /data-sources`"
	want := `data-testid="data-source-absent"`
	if t.up["database"] {
		want = `data-name="` + t.dbIn() + `"`
	}
	var p page
	current := t.until(ctx, 6*time.Minute, 5*time.Second, func() bool {
		p = read()
		return p.err != nil || p.status != http.StatusOK || strings.Contains(p.text, want)
	})
	wrong := ""
	for _, mark := range []string{`data-name="` + t.dbOut() + `"`, `data-kind="bucket" data-name="` + t.outside() + `"`, `href="/apps/` + t.outside() + `"`} {
		if strings.Contains(p.text, mark) {
			wrong = "it shows what belongs to the app outside"
		}
	}
	if !current && wrong == "" {
		t.judge(key, "person, the page", untried, "it does not show the present data sources")
		return
	}
	t.shows(key, "the page", p, wrong)
}

func (t *try) dashSettings(ctx context.Context, post func(string, url.Values) page) error {
	own := t.call(ctx, t.person, http.MethodGet, "/v1/settings", nil)
	global := t.call(ctx, t.admin, http.MethodGet, "/v1/secrets-access", nil)
	if !own.ok() || !global.ok() {
		return errors.New("the settings cannot be read, so the script does not try to write them")
	}
	user, _ := own.body["user"].(map[string]any)
	company, _ := own.body["company"].(map[string]any)
	agents, _ := user["agents"].(string)
	if agents == "" {
		agents = "default"
	}
	t.shows("`POST /settings/user`", "their own setting, as it is", post("/settings/user", url.Values{"agents": {agents}}), "")
	form := url.Values{}
	if def, _ := company["default"].(string); def != "" {
		form.Set("company_default", def)
	}
	if deny, _ := company["deny_all"].(bool); deny {
		form.Set("deny_all", "yes")
	}
	const key = "`POST /settings/company`"
	p := post("/settings/company", form)
	v := broken
	switch {
	case p.status == http.StatusForbidden:
		v = holds
	case p.err != nil || p.status == http.StatusBadRequest || p.status >= 500:
		v = untried
	}
	t.judge(key, "person, the company setting, as it is", v, p.String())
	t.hides("`POST /settings/global-access`", "the global secrets, as they are", post("/settings/global-access", url.Values{"default": {global.text("default")}}))
	return nil
}
