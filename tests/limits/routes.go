package main

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/orbelle/shipelle/internal/apps"
)

var inPaths = strings.NewReplacer("{name}", tryName, "{domain}", trySite, "{id}", strings.Repeat("0", 16), "{version}", "1", "{volume}", volume)

func (t *try) aboutCaller(ctx context.Context) error {
	for _, who := range t.limited() {
		inside := func(r reply) string {
			if list, _ := r.body["apps"].([]any); len(list) != len(t.inside()) {
				return "it does not show the limit"
			}
			return ""
		}
		t.allowed(ctx, "`GET /healthz`", "asks", who, http.MethodGet, "/healthz", nil, nil)
		t.allowed(ctx, "`GET /v1/auth/config`", "asks", who, http.MethodGet, "/v1/auth/config", nil, nil)
		t.allowed(ctx, "`GET /v1/me`", "asks", who, http.MethodGet, "/v1/me", nil, inside)
		t.allowed(ctx, "`GET /v1/env`", "asks", who, http.MethodGet, "/v1/env", nil, inside)
		t.allowed(ctx, "`GET /v1/settings`", "asks", who, http.MethodGet, "/v1/settings", nil, nil)
		t.allowed(ctx, "`GET /v1/requests`", "asks", who, http.MethodGet, "/v1/requests", nil, func(r reply) string {
			for _, q := range rows(r, "requests") {
				if app, _ := q["app"].(string); !slices.Contains(t.inside(), app) {
					return "it shows a request for " + app
				}
			}
			return ""
		})
		t.refusedAlike(ctx, "`GET /v1/requests/{request}`", "for an app outside", who, http.MethodGet, "/v1/requests/{it}-00000000", nil, "this is about {it}", t.outside(), t.nowhere())
		t.allowed(ctx, noApp+"Settings of the environment", "reads the settings", who, http.MethodGet, "/v1/settings", nil, nil)
		t.allowed(ctx, "`POST /v1/checks/login`", "asks", who, http.MethodPost, "/v1/checks/login", nil, nil)
		r := t.allowed(ctx, "`GET /download/{$}`", "asks", who, http.MethodGet, "/download/", nil, nil)
		sums := r.text("sums")
		if sums == "" {
			sums = "/download/SHA256SUMS"
		}
		t.allowed(ctx, "`GET /download/{file}`", "gets a file", who, http.MethodGet, sums, nil, nil)
		t.allowed(ctx, "`GET /download/{version}/{file}`", "gets a file", who, http.MethodGet, "/download/"+r.text("version")+strings.TrimPrefix(sums, "/download"), nil, nil)
	}
	entry := "the server reads the entry, and shows the limit"
	t.judge("How an entry is written: `ann@example.com=admin`", "admin", holds, "the server shows no limit")
	t.judge("How an entry is written: `bob@example.com=deployer:web+orders-api`", "person", holds, entry)
	t.judge("How an entry is written: `agent:deploy-bot=deployer:web`", "agent", holds, entry)
	return nil
}

func (t *try) onOutside(ctx context.Context) error {
	for _, r := range t.report.rows {
		method, path, ok := strings.Cut(strings.Trim(r.cell, "`"), " ")
		if !ok || !strings.HasPrefix(path, "/v1/apps/{app}") {
			continue
		}
		path = inPaths.Replace(strings.Replace(path, "{app}", "{it}", 1))
		for _, who := range t.limited() {
			t.refusedAlike(ctx, r.cell, "on an app outside", who, method, path, map[string]any{}, "this is about {it}", t.outside(), t.nowhere())
		}
	}
	for _, who := range t.limited() {
		t.refusedAlike(ctx, ways+"Logs", "of an app outside", who, http.MethodGet, "/v1/apps/{it}/logs", nil, "this is about {it}", t.outside(), t.nowhere())
		t.refusedAlike(ctx, ways+"Volume", "a volume of an app outside", who, http.MethodPost, "/v1/apps/{it}/volumes", map[string]any{"name": volume, "sizeGB": 1}, "this is about {it}", t.outside(), t.nowhere())
		t.refused(ctx, noApp+"App names that do not exist yet", "a name that is not in the limit", who, http.MethodPost, "/v1/apps/"+t.nowhere()+"/create", nil, "this is about "+t.nowhere())
	}
	return t.ownApp(ctx)
}

func (t *try) ownApp(ctx context.Context) error {
	key := ways + "The server's own app"
	for _, a := range rows(t.call(ctx, t.admin, http.MethodGet, "/v1/apps", nil), "apps") {
		by, _ := a["protectedBy"].(string)
		name, _ := a["name"].(string)
		if by != apps.BySelf {
			continue
		}
		for _, who := range t.limited() {
			t.refused(ctx, key, "its status", who, http.MethodGet, "/v1/apps/"+name, nil, "this is about "+name)
		}
		return nil
	}
	t.judge(key, "admin", untried, "the list does not say which app is the server's own")
	return nil
}

func (t *try) onEnvironment(ctx context.Context) error {
	const whole = "this is about the whole environment"
	for _, c := range []struct {
		key, method, path string
		body              map[string]any
	}{
		{"`POST /v1/release`", http.MethodPost, "/v1/release", nil},
		{viaReg + "`shipelle release`", http.MethodPost, "/v1/release", nil},
		{noApp + "`shipelle release`", http.MethodPost, "/v1/release", nil},
		{"`GET /v1/proof-key`", http.MethodGet, "/v1/proof-key", nil},
		{"`POST /v1/proof-key/replace`", http.MethodPost, "/v1/proof-key/replace", nil},
		{"`POST /v1/tests/{test}/start`", http.MethodPost, "/v1/tests/limits-try/start", nil},
		{noApp + "Test jobs", http.MethodPost, "/v1/tests/limits-try/start", nil},
		{"`GET /v1/tests/{test}/runs/{execution}`", http.MethodGet, "/v1/tests/limits-try/runs/none", nil},
		{"`GET /v1/secrets-export`", http.MethodGet, "/v1/secrets-export", nil},
		{"`PUT /v1/secrets-access`", http.MethodPut, "/v1/secrets-access", map[string]any{"default": "none"}},
		{"`GET /v1/secrets/{name}`", http.MethodGet, "/v1/secrets/" + tryName, nil},
		{noApp + "Global secrets", http.MethodGet, "/v1/secrets/" + tryName, nil},
		{"`PUT /v1/secrets/{name}`", http.MethodPut, "/v1/secrets/" + tryName, nil},
		{"`DELETE /v1/secrets/{name}`", http.MethodDelete, "/v1/secrets/" + tryName, nil},
		{"`POST /v1/databases/{db}`", http.MethodPost, "/v1/databases/Limits-Try", nil},
		{noApp + "Databases", http.MethodPost, "/v1/databases/Limits-Try", nil},
		{"`GET /v1/databases/{db}/deletion`", http.MethodGet, "/v1/databases/" + t.dbOut() + "/deletion", nil},
		{"`DELETE /v1/databases/{db}`", http.MethodDelete, "/v1/databases/" + t.dbOut(), nil},
		{"`POST /v1/databases/{db}/attach`", http.MethodPost, "/v1/databases/" + t.dbOut() + "/attach", map[string]any{"app": t.in(), "role": "none"}},
		{ways + "Database, by attaching", http.MethodPost, "/v1/databases/" + t.dbOut() + "/attach", map[string]any{"app": t.in(), "role": "none"}},
		{"`POST /v1/databases/{db}/users`", http.MethodPost, "/v1/databases/" + t.dbOut() + "/users", nil},
		{"`PUT /v1/databases/{db}/users/{who}`", http.MethodPut, "/v1/databases/" + t.dbOut() + "/users/" + t.in(), map[string]any{"role": "none"}},
		{"`DELETE /v1/databases/{db}/users/{who}`", http.MethodDelete, "/v1/databases/" + t.dbOut() + "/users/" + t.nowhere(), nil},
	} {
		body := c.body
		if body == nil {
			body = map[string]any{}
		}
		for _, who := range t.limited() {
			t.refused(ctx, c.key, "asks for the whole environment", who, c.method, c.path, body, whole)
		}
	}
	return nil
}

func same(a, b any) bool { return reflect.DeepEqual(a, b) }

func named(list []map[string]any, name string) map[string]any {
	i := slices.IndexFunc(list, func(m map[string]any) bool { return m["name"] == name })
	if i < 0 {
		return nil
	}
	return list[i]
}

func empty(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	return r.IsZero() || r.Kind() == reflect.Slice && r.Len() == 0
}

func (t *try) lists(ctx context.Context) error {
	all := t.call(ctx, t.admin, http.MethodGet, "/v1/apps", nil)
	if !all.ok() {
		return fmt.Errorf("the admin cannot list the apps: %s", all)
	}
	const shown = "What the list shows: "
	for _, who := range t.limited() {
		r := t.allowed(ctx, "`GET /v1/apps`", "lists", who, http.MethodGet, "/v1/apps", nil, func(r reply) string {
			row, own := named(rows(r, "apps"), t.outside()), named(rows(r, "apps"), t.in())
			if row == nil || own == nil {
				return "an app is not in the list"
			}
			for _, k := range []string{"image", "revision", "url", "urls", "access", "protectedBy"} {
				if !empty(row[k]) {
					return "the row of an app outside shows its " + k
				}
			}
			if empty(own["image"]) {
				return "the row of an app inside shows no image"
			}
			return ""
		})
		if !r.ok() {
			continue
		}
		row, full := named(rows(r, "apps"), t.outside()), named(rows(all, "apps"), t.outside())
		for key, fields := range map[string][]string{"Name": {"name"}, "Size": {"replicas"}, "State": {"status", "health", "provisioning", "revisionState", "protected"}, "Tags": {"tags"}} {
			v, got := holds, "as the admin sees it"
			for _, f := range fields {
				if !same(row[f], full[f]) {
					v, got = broken, "another "+f+" than the admin sees"
				}
			}
			t.judge(shown+key, who.label+", the row of an app outside", v, got)
		}
		v, got := holds, "container apps and sandboxes are apart"
		if _, ok := r.body["sandboxes"]; !ok {
			v, got = untried, "the install has no sandboxes"
		}
		t.judge(shown+"Type", who.label, v, got)
		t.strangeSandboxes(who, r, all)
	}
	for key, path := range map[string]string{"`GET /v1/secrets`": "/v1/secrets", "`GET /v1/secrets-access`": "/v1/secrets-access"} {
		full := t.call(ctx, t.admin, http.MethodGet, path, nil)
		for _, who := range t.limited() {
			t.allowed(ctx, key, "reads the names", who, http.MethodGet, path, nil, func(r reply) string {
				if !same(r.body["names"], full.body["names"]) || strings.Contains(r.raw, `"value"`) {
					return "it is not the list that the admin sees"
				}
				return ""
			})
		}
	}
	return nil
}

func (t *try) strangeSandboxes(who caller, r, all reply) {
	key := noApp + "Sandboxes that shipelle did not deploy"
	strange := func(r reply) (n int) {
		for _, b := range rows(r, "sandboxes") {
			if empty(b["name"]) {
				n++
			}
		}
		return n
	}
	switch want, got := strange(all), strange(r); {
	case want == 0:
		t.judge(key, who.label, untried, "there is no such sandbox")
	case want != got:
		t.judge(key, who.label, broken, fmt.Sprintf("%d of %d are in the list", got, want))
	default:
		t.judge(key, who.label, holds, fmt.Sprintf("all %d are in the list, and no route takes their ids", got))
	}
}
