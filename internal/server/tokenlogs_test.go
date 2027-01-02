package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
	"github.com/orbelle/shipelle/internal/loganalytics"
)

func TestDeployTokenReadsTheLogsOfItsAppOnlyWhenThatWasChosen(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	azfake.Dev(e.az)
	e.s.Logs = loganalytics.Client{BaseURL: e.az.URL, Tokens: staticTokens("logs-tok"), HTTP: e.az.Client()}
	queries := 0
	e.az.Logs = func(q string) (int, string) {
		queries++
		if !strings.Contains(q, "ContainerAppName_s == 'web'") {
			return 400, `{"error":"unexpected query"}`
		}
		return 200, azfake.Rows([]any{"2026-11-22T06:00:01Z", "web--r2", "stdout", "42 tests passed"})
	}

	reads := e.create(t, "web", `{"name":"gate","logs":true}`)
	code, body := e.call(t, "GET", "/v1/apps/web/logs", reads["token"], "")
	if code != 200 || !strings.Contains(body, `"line":"42 tests passed"`) {
		t.Fatalf("logs with the option: %d %s", code, body)
	}
	if want := `"msg":"app.logs","caller":"token:` + reads["id"] + ` (web)"`; !strings.Contains(e.logs.String(), want) {
		t.Errorf("the server did not log the call as %s:\n%s", want, e.logs.String())
	}

	queries = 0
	if code, body := e.call(t, "GET", "/v1/apps/api/logs", reads["token"], ""); code != 403 || !strings.Contains(body, "may only deploy, push images for, prove the health of and read the status and logs of web") {
		t.Errorf("logs of another app: %d %s", code, body)
	}

	without := e.create(t, "web", `{"name":"ci"}`)
	id, old := newDeployToken()
	stored, _ := json.Marshal(map[string]string{"hash": hashDeployToken(old), "app": "web", "name": "old", "created_by": "dev@example.com", "created": regNow.Format(time.RFC3339), "expires": regNow.Add(DefaultTokenTTL).Format(time.RFC3339)})
	e.fv.secrets[TokenVaultPrefix+id] = string(stored)
	for name, tok := range map[string]string{"without the option": without["token"], "made before the option": old} {
		if code, body := e.call(t, "GET", "/v1/apps/web/logs", tok, ""); code != 403 || !strings.Contains(body, "a deploy token for app web may only deploy, push images for, prove the health of and read the status of web") {
			t.Errorf("logs with a token %s: %d %s", name, code, body)
		}
	}
	if queries != 0 {
		t.Errorf("%d refused calls read the logs", queries)
	}

	_, body = e.call(t, "GET", "/v1/apps/web/tokens", e.person(), "")
	var list struct {
		Tokens []struct {
			ID   string `json:"id"`
			Logs bool   `json:"logs"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list.Tokens) != 3 {
		t.Fatalf("list: %v %s", err, body)
	}
	for _, tok := range list.Tokens {
		if tok.Logs != (tok.ID == reads["id"]) {
			t.Errorf("the list says logs %v for %s", tok.Logs, tok.ID)
		}
	}
}

func TestSecretsTokenCannotBeMadeToReadLogs(t *testing.T) {
	t.Parallel()
	e := newTokenAPI(t)
	if code, body := e.call(t, "POST", "/v1/apps/hello/tokens", e.person(), `{"scope":"secrets","logs":true}`); code != 400 || !strings.Contains(body, "only a token with the scope deploy may read logs") {
		t.Fatalf("secrets token with logs: %d %s", code, body)
	}
}
