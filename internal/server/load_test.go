package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/orbelle/shipelle/internal/azfake"
)

var loadShown = []string{
	`<dd data-testid="load-requests">3456</dd>`,
	`<dd data-testid="load-errors">12 (status 5xx)</dd>`,
	`<dd data-testid="load-response-time">84 ms average, 2300 ms highest</dd>`,
	`<dd data-testid="load-cpu">0.120 cores average, 0.480 cores highest</dd>`,
	`<dd data-testid="load-memory">180 MiB average, 240 MiB highest</dd>`,
	`<dd data-testid="load-replicas">3 at most in one revision</dd>`,
}

const loadSource = `data-src="/apps/web/load?part=1"`

func TestAppPageShowsTheLoad(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	e.az.Metrics = azfake.Load
	c, _ := e.session(t)
	seen := map[string]string{}
	for _, who := range []string{"deployer", "reader", "agent"} {
		get := func(path string) string {
			t.Helper()
			var r reply
			if who == "agent" {
				r = e.doHeaders(t, "GET", path, nil, nil, bearer(testAgentKey))
			} else {
				e.server.People = people(t, "dev@example.com="+who)
				r = e.do(t, "GET", path, []*http.Cookie{c}, nil, "")
			}
			if r.code != http.StatusOK {
				t.Fatalf("%s, GET %s: %d %s", who, path, r.code, r.body)
			}
			return r.body
		}
		if page := get("/apps/web"); !strings.Contains(page, loadSource) || !strings.Contains(page, "Load, last hour") {
			t.Errorf("the app page of a %s has no load", who)
		}
		seen[who] = get("/apps/web/load?part=1")
		full := get("/apps/web/load")
		for _, s := range loadShown {
			if !strings.Contains(seen[who], s) || !strings.Contains(full, s) {
				t.Errorf("the load of a %s lacks %s: %s", who, s, seen[who])
			}
		}
		if strings.Contains(seen[who], "<html") || !strings.Contains(full, "<html") {
			t.Errorf("the part and the page of a %s: %s", who, full)
		}
	}
	if seen["reader"] != seen["deployer"] {
		t.Errorf("a reader sees %s, a deployer %s", seen["reader"], seen["deployer"])
	}
	e.server.People = people(t, "boss@example.com=admin")
	if r := e.do(t, "GET", "/apps/web/load?part=1", []*http.Cookie{c}, nil, ""); r.code != http.StatusForbidden {
		t.Errorf("a person who is not on the list: %d %s", r.code, r.body)
	}
}

func TestAppPageWithoutTheMetrics(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	ended := make(chan struct{})
	for name, metrics := range map[string]func(url.Values) (int, string){
		"refused": func(url.Values) (int, string) { return http.StatusServiceUnavailable, "azure-detail" },
		"silent": func(url.Values) (int, string) {
			<-ended
			return http.StatusOK, "{}"
		},
	} {
		e.az.Metrics = metrics
		page := e.do(t, "GET", "/apps/web", []*http.Cookie{c}, nil, "")
		for _, s := range []string{loadSource, `data-missing="The metrics are missing."`, "web--r2", "db-password", `action="/apps/web/scale"`} {
			if page.code != http.StatusOK || !strings.Contains(page.body, s) {
				t.Errorf("%s: the page lacks %s: %d", name, s, page.code)
			}
		}
		load := e.do(t, "GET", "/apps/web/load?part=1", []*http.Cookie{c}, nil, "")
		if load.code != http.StatusOK || !strings.Contains(load.body, "The metrics are missing") || strings.Contains(load.body, "azure-detail") {
			t.Errorf("%s: %d %s", name, load.code, load.body)
		}
	}
	close(ended)
	if strings.Count(e.logs.String(), `"msg":"app.load"`) != 2 {
		t.Errorf("the reasons are not logged: %s", e.logs.String())
	}
}
