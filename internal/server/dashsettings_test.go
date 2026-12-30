package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestDashboardSecretAccessToggle(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	jar := []*http.Cookie{c}
	page := e.do(t, "GET", "/apps/web", jar, nil, "")
	for _, s := range []string{`data-testid="access-default"`, `action="/apps/web/secrets-access"`, `<table class="access" data-testid="secrets">`, `<th>Key</th><th>Setting</th>`, `<tr data-testid="secret" data-name="db-password">`, `data-testid="secret-setting"`, `<option value="all" selected>Inherited (all)</option><option value="operator">Operator only</option>`} {
		if !strings.Contains(page.body, s) {
			t.Fatalf("app page lacks %s:\n%s", s, page.body)
		}
	}
	if strings.Contains(page.body, "s3cret-value") {
		t.Fatal("a value on the page")
	}
	refused := []struct {
		name   string
		form   url.Values
		origin string
		code   int
	}{
		{"no csrf", url.Values{"name": {"db-password"}, "mark": {"operator"}}, "", 403},
		{"foreign origin", url.Values{"csrf": {csrf}, "name": {"db-password"}, "mark": {"operator"}}, "https://evil.example", 403},
		{"bad mark", url.Values{"csrf": {csrf}, "name": {"db-password"}, "mark": {"maybe"}}, "", 400},
		{"bad default", url.Values{"csrf": {csrf}, "default": {"nobody"}}, "", 400},
		{"nothing", url.Values{"csrf": {csrf}}, "", 400},
	}
	for _, rc := range refused {
		if r := e.do(t, "POST", "/apps/web/secrets-access", jar, rc.form, rc.origin); r.code != rc.code {
			t.Errorf("%s: %d, want %d", rc.name, r.code, rc.code)
		}
	}
	r := e.do(t, "POST", "/apps/web/secrets-access", jar, url.Values{"csrf": {csrf}, "name": {"db-password"}, "mark": {"operator"}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/apps/web?done=access" {
		t.Fatalf("mark: %d %s", r.code, r.body)
	}
	a, err := e.server.scopeAccess(context.Background(), "web")
	if err != nil || strings.Join(a.OperatorOnly, ",") != "db-password" {
		t.Fatalf("access after the toggle: %+v %v", a, err)
	}
	page = e.do(t, "GET", "/apps/web?done=access", jar, nil, "")
	if !strings.Contains(page.body, `data-testid="operator-only"`) || !strings.Contains(page.body, `<option value="all">Inherited (all)</option><option value="operator" selected>Operator only</option>`) || !strings.Contains(page.body, "Secret access saved.") {
		t.Fatalf("page after the toggle:\n%s", page.body)
	}
	r = e.do(t, "POST", "/apps/web/secrets-access", jar, url.Values{"csrf": {csrf}, "name": {"db-password"}, "mark": {"all"}}, publicURL)
	if r.code != http.StatusSeeOther {
		t.Fatalf("inherit: %d %s", r.code, r.body)
	}
	if a, err := e.server.scopeAccess(context.Background(), "web"); err != nil || len(a.OperatorOnly) != 0 {
		t.Fatalf("access after inherit: %+v %v", a, err)
	}
	r = e.do(t, "POST", "/apps/web/secrets-access", jar, url.Values{"csrf": {csrf}, "default": {"operator"}}, publicURL)
	if r.code != http.StatusSeeOther {
		t.Fatalf("default operator: %d %s", r.code, r.body)
	}
	page = e.do(t, "GET", "/apps/web", jar, nil, "")
	if !strings.Contains(page.body, `<option value="operator" selected>operator only</option>`) {
		t.Fatalf("the default is not shown:\n%s", page.body)
	}
	if !strings.Contains(page.body, `<option value="all" selected>Inherited (operator only)</option>`) || !strings.Contains(page.body, `data-testid="operator-only"`) {
		t.Fatalf("an inherited key does not follow the operator default:\n%s", page.body)
	}
	if a, _ := e.server.scopeAccess(context.Background(), "web"); len(a.OperatorOnly) != 0 {
		t.Fatalf("the default marked the key: %+v", a)
	}
	r = e.do(t, "POST", "/apps/web/secrets-access", jar, url.Values{"csrf": {csrf}, "default": {"all"}}, publicURL)
	if r.code != http.StatusSeeOther {
		t.Fatalf("default all: %d %s", r.code, r.body)
	}
	page = e.do(t, "GET", "/apps/web", jar, nil, "")
	if !strings.Contains(page.body, `<option value="all" selected>Inherited (all)</option>`) || strings.Contains(page.body, `data-testid="operator-only"`) {
		t.Fatalf("an inherited key does not follow the all default:\n%s", page.body)
	}
	if !strings.Contains(e.logs.String(), `"msg":"secrets.access","caller":"dev@example.com"`) {
		t.Fatalf("not audited:\n%s", e.logs.String())
	}
}

func TestDashboardSettingsPage(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	e.fv.secrets["global--shared-token"] = "gl0bal-value"
	c, csrf := e.session(t)
	jar := []*http.Cookie{c}
	page := e.do(t, "GET", "/settings", jar, nil, "")
	for _, s := range []string{`data-testid="effective-value">allowed`, "the company default", `action="/settings/user"`, `data-testid="company-readonly"`, `action="/settings/global-access"`, `data-testid="settings-link"`} {
		if !strings.Contains(page.body, s) {
			t.Fatalf("settings page lacks %s:\n%s", s, page.body)
		}
	}
	if strings.Contains(page.body, `action="/settings/company"`) {
		t.Fatal("a non-admin is offered the company form")
	}
	if r := e.do(t, "POST", "/settings/company", jar, url.Values{"csrf": {csrf}, "company_default": {"deny"}}, publicURL); r.code != http.StatusForbidden {
		t.Fatalf("non-admin company change: %d %s", r.code, r.body)
	}
	if r := e.do(t, "POST", "/settings/user", jar, url.Values{"csrf": {csrf}, "agents": {"sometimes"}}, publicURL); r.code != http.StatusBadRequest {
		t.Fatalf("bad user setting: %d", r.code)
	}
	r := e.do(t, "POST", "/settings/user", jar, url.Values{"csrf": {csrf}, "agents": {"deny"}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/settings?done=user" {
		t.Fatalf("user deny: %d %s", r.code, r.body)
	}
	page = e.do(t, "GET", "/settings?done=user", jar, nil, "")
	if !strings.Contains(page.body, `data-testid="effective-value">denied`) || !strings.Contains(page.body, "your setting") || !strings.Contains(page.body, `value="deny" checked`) {
		t.Fatalf("after user deny:\n%s", page.body)
	}
	e.server.Admins = []string{"dev@example.com"}
	page = e.do(t, "GET", "/settings", jar, nil, "")
	if !strings.Contains(page.body, `action="/settings/company"`) {
		t.Fatal("an admin is not offered the company form")
	}
	r = e.do(t, "POST", "/settings/company", jar, url.Values{"csrf": {csrf}, "company_default": {"allow"}, "deny_all": {"yes"}}, publicURL)
	if r.code != http.StatusSeeOther {
		t.Fatalf("admin company change: %d %s", r.code, r.body)
	}
	page = e.do(t, "GET", "/settings", jar, nil, "")
	if !strings.Contains(page.body, "the company setting (deny for every user)") {
		t.Fatalf("deny all not shown:\n%s", page.body)
	}
	if !strings.Contains(page.body, `<table class="access" data-testid="secrets">`) || !strings.Contains(page.body, `<th>Key</th><th>Setting</th>`) || !strings.Contains(page.body, `<tr data-testid="secret" data-name="shared-token">`) || strings.Contains(page.body, "gl0bal-value") {
		t.Fatalf("settings page has no global secrets table:\n%s", page.body)
	}
	r = e.do(t, "POST", "/settings/global-access", jar, url.Values{"csrf": {csrf}, "name": {"shared-token"}, "mark": {"operator"}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/settings?done=access" {
		t.Fatalf("global row: %d %s", r.code, r.body)
	}
	if a, _ := e.server.scopeAccess(context.Background(), "global"); strings.Join(a.OperatorOnly, ",") != "shared-token" {
		t.Fatalf("global row access: %+v", a)
	}
	page = e.do(t, "GET", "/settings", jar, nil, "")
	if !strings.Contains(page.body, `<option value="all">Inherited (all)</option><option value="operator" selected>Operator only</option>`) {
		t.Fatalf("global row not shown as operator only:\n%s", page.body)
	}
	r = e.do(t, "POST", "/settings/global-access", jar, url.Values{"csrf": {csrf}, "default": {"operator"}}, publicURL)
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/settings?done=access" {
		t.Fatalf("global default: %d %s", r.code, r.body)
	}
	if a, _ := e.server.scopeAccess(context.Background(), "global"); a.Default != AccessOperator {
		t.Fatalf("global access: %+v", a)
	}
	logs := e.logs.String()
	if strings.Count(logs, `"msg":"settings.change"`) != 2 || !strings.Contains(logs, `"msg":"settings.change refused"`) {
		t.Fatalf("audit:\n%s", logs)
	}
}
