package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const startStopSecret = "shipelledt_0123456789abcdef_SECRET"

func startStopServer(t *testing.T, calls *[]string) func(env map[string]string) deps {
	srv := newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*calls = append(*calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(body))
		token := map[string]any{"id": "0123456789abcdef", "name": "night", "scope": "start-stop", "apps": []string{"web", "api"}, "created_by": "dev@example.com", "created": "2026-12-03T00:00:00Z", "expires": "2027-03-03T00:00:00Z"}
		var answer any
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/apps/web/tokens":
			token["token"] = startStopSecret
			answer = token
		case "GET /v1/apps/api/tokens":
			hidden := map[string]any{"id": "fedcba9876543210", "name": "part", "scope": "start-stop", "apps": []string{"api"}, "appsOutside": 2}
			answer = map[string]any{"env": "dev", "app": "api", "tokens": []any{token, hidden, map[string]any{"id": "00112233aabbccdd", "name": "ci", "scope": "deploy"}}}
		case "DELETE /v1/apps/api/tokens/0123456789abcdef":
			answer = map[string]any{"scope": "start-stop", "apps": []string{"web", "api"}, "revoked": true}
		case "GET /v1/env":
			answer = map[string]any{"env": "dev", "account": "token:0123456789abcdef (web, api)"}
		case "GET /v1/apps":
			answer = map[string]any{"env": "dev", "apps": []any{map[string]any{"name": "web"}, map[string]any{"name": "api"}}}
		case "GET /v1/apps/web":
			answer = map[string]any{"env": "dev", "app": map[string]any{"name": "web"}}
		case "POST /v1/apps/web/stop", "POST /v1/apps/web/start":
			answer = map[string]any{"app": "web", "state": "done"}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	return func(env map[string]string) deps { return (&fakeTokenServer{srv: srv}).deps(env) }
}

func TestTokensCreateListAndRevokeForSeveralApps(t *testing.T) {
	var calls []string
	d := startStopServer(t, &calls)(map[string]string{"SHIPELLE_TOKEN": "person-token"})
	code, out, errOut := runCmd(d, "tokens", "create", "web", "api", "--scope", "start-stop", "--name", "night", "--expiry", "30d")
	if code != 0 || out != startStopSecret+"\n" || strings.Contains(errOut, "SECRET") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	for _, want := range []string{"start-stop token 0123456789abcdef (night) for app web, api in env dev", "shown only now", APITokenEnv, "It may run shipelle env, shipelle apps, shipelle status, shipelle stop and shipelle start for web, api only"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("create lacks %q: %s", want, errOut)
		}
	}
	if want := `POST /v1/apps/web/tokens Bearer person-token {"apps":["api"],"expiry":"30d","logs":false,"name":"night","scope":"start-stop"}`; strings.TrimSpace(calls[0]) != want {
		t.Errorf("create sent %s", calls[0])
	}
	code, out, _ = runCmd(d, "tokens", "list", "api")
	rows := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(rows) != 4 {
		t.Fatalf("list: %d %q", code, out)
	}
	for i, end := range []string{"APPS", "  web, api", "  api and 2 outside your limit", "  api"} {
		if !strings.HasSuffix(rows[i], end) {
			t.Errorf("row %d does not end with %q: %q", i, end, rows[i])
		}
	}
	if !strings.Contains(rows[1], "start-stop") {
		t.Errorf("the list lacks the scope: %q", rows[1])
	}
	code, out, _ = runCmd(d, "tokens", "revoke", "api", "0123456789abcdef")
	if code != 0 || out != "revoked start-stop token 0123456789abcdef in env dev for all of its apps: web, api\n" {
		t.Errorf("revoke: %d %q", code, out)
	}
	var revoked struct {
		Env, App, ID string
		Apps         []string
		Revoked      bool
	}
	code, out, _ = runCmd(d, "tokens", "revoke", "api", "0123456789abcdef", "--json")
	if err := json.Unmarshal([]byte(out), &revoked); code != 0 || err != nil || !revoked.Revoked || revoked.Env != "dev" || revoked.App != "api" || strings.Join(revoked.Apps, ",") != "web,api" {
		t.Errorf("revoke --json: %d %q", code, out)
	}
}

func TestOnlyAStartStopTokenTakesMoreThanOneApp(t *testing.T) {
	var calls []string
	d := startStopServer(t, &calls)(map[string]string{"SHIPELLE_TOKEN": "person-token"})
	for _, args := range [][]string{{"web", "api"}, {"web", "api", "--scope", "deploy"}, {"web", "api", "--scope", "secrets"}} {
		if code, out, errOut := runCmd(d, append([]string{"tokens", "create"}, args...)...); code != 2 || out != "" || !strings.Contains(errOut, "only a token with --scope start-stop takes more than one app") {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	for _, args := range [][]string{{"create", "web", "Bad", "--scope", "start-stop"}, {"list", "web", "api"}, {"revoke", "web", "api", "0123456789abcdef"}} {
		if code, _, errOut := runCmd(d, append([]string{"tokens"}, args...)...); code != 2 {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if len(calls) != 0 {
		t.Errorf("a refused command reached the server: %v", calls)
	}
}

func TestAProgramUsesAStartStopToken(t *testing.T) {
	var calls []string
	d := startStopServer(t, &calls)(map[string]string{APITokenEnv: startStopSecret, "SHIPELLE_TOKEN": "person-token"})
	for _, args := range [][]string{{"env"}, {"apps"}, {"status", "web"}, {"stop", "web"}, {"start", "web"}} {
		if code, out, errOut := runCmd(d, args...); code != 0 || !strings.Contains(out, "web") {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	for _, call := range calls {
		if !strings.Contains(call, " Bearer "+startStopSecret+" ") {
			t.Errorf("not sent with the token: %s", call)
		}
	}
}

func TestHelpSaysWhatAStartStopTokenDoes(t *testing.T) {
	for topic, wants := range map[string][]string{
		"auth": {"shipelle tokens create web orders-api --scope start-stop", "shipelle tokens revoke", "shipelle destroy"},
		"apps": {"--scope start-stop", "lists only the apps"},
	} {
		for _, want := range wants {
			if !strings.Contains(topicText(topic), want) {
				t.Errorf("shipelle help %s lacks %q", topic, want)
			}
		}
	}
	_, _, usage := runCmd(deps{}, "tokens")
	if !strings.Contains(usage, "shipelle tokens create <app> [<app>...] --scope start-stop") {
		t.Errorf("usage: %s", usage)
	}
}
