package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func TestFrontendImports(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "list", "-deps", "github.com/orbelle/shipelle/internal/front").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v %s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, banned := range []string{"github.com/orbelle/shipelle/internal/server", "github.com/orbelle/shipelle/internal/arm", "github.com/orbelle/shipelle/internal/apps", "github.com/orbelle/shipelle/internal/loganalytics", "github.com/orbelle/shipelle/internal/dashback", "github.com/orbelle/shipelle/internal/pgadmin", "github.com/jackc/pgx"} {
			if dep == banned || strings.HasPrefix(dep, banned+"/") {
				t.Errorf("the frontend imports %s: it must reach Azure and the cache only through the backend's gRPC client", dep)
			}
		}
	}
}

type sse struct {
	resp   *http.Response
	lines  chan string
	cancel context.CancelFunc
}

func (e *dashEnv) openEventsAt(t *testing.T, path string, h http.Header, cookies []*http.Cookie) *sse {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+path, nil)
	for k, v := range h {
		req.Header[k] = v
	}
	for _, c := range cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	resp, err := e.plain.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s := &sse{resp: resp, lines: make(chan string, 256), cancel: cancel}
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
	})
	go func() {
		defer close(s.lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			s.lines <- sc.Text()
		}
	}()
	return s
}

func (e *dashEnv) openWatched(t *testing.T, h http.Header, cookies []*http.Cookie) *sse {
	t.Helper()
	s := e.openEventsAt(t, "/events?since=99", h, cookies)
	if s.resp.StatusCode != 200 {
		t.Fatalf("events: %d", s.resp.StatusCode)
	}
	if ev, _ := s.next(t, 10*time.Second); ev.name != "change" {
		t.Fatalf("the first event of a page of another server: %+v", ev)
	}
	return s
}

type sseEvent struct {
	name, id, data string
}

func (s *sse) next(t *testing.T, within time.Duration) (sseEvent, []string) {
	t.Helper()
	var ev sseEvent
	var comments []string
	deadline := time.After(within)
	for {
		select {
		case l, ok := <-s.lines:
			if !ok {
				t.Fatal("the event stream closed")
			}
			switch {
			case l == "" && ev.name != "":
				return ev, comments
			case strings.HasPrefix(l, ":"):
				comments = append(comments, l)
			case strings.HasPrefix(l, "event: "):
				ev.name = strings.TrimPrefix(l, "event: ")
			case strings.HasPrefix(l, "id: "):
				ev.id = strings.TrimPrefix(l, "id: ")
			case strings.HasPrefix(l, "data: "):
				ev.data = strings.TrimPrefix(l, "data: ")
			}
		case <-deadline:
			t.Fatalf("no event within %s (comments %v)", within, comments)
		}
	}
}

func (e *dashEnv) setHealth(health string) {
	apps := azfake.GroupPath + "/providers/Microsoft.App/containerApps/web"
	e.az.ARM[apps+"/revisions"] = `{"value":[
		{"name":"web--r1","properties":{"createdTime":"2026-11-21T06:00:00Z","active":true,"replicas":1,"healthState":"Healthy","runningState":"Running"}},
		{"name":"web--r2","properties":{"createdTime":"2026-11-22T06:00:00Z","active":true,"replicas":2,"healthState":"` + health + `","runningState":"Running"}}
	]}`
}

func TestEventsPushAChange(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	s := e.openWatched(t, nil, []*http.Cookie{c})
	if s.resp.StatusCode != 200 || s.resp.Header.Get("Content-Type") != "text/event-stream" || s.resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("events: %d %v", s.resp.StatusCode, s.resp.Header)
	}
	e.setHealth("Unhealthy")
	e.collect(t)
	ev, _ := s.next(t, 5*time.Second)
	var body struct {
		Version uint64   `json:"version"`
		Changed []string `json:"changed"`
	}
	if err := json.Unmarshal([]byte(ev.data), &body); err != nil || ev.name != "change" || ev.id == "" || len(body.Changed) != 1 || body.Changed[0] != "web" {
		t.Fatalf("change event: %+v %v", ev, err)
	}
	rows := e.do(t, "GET", "/?part=rows&f=", []*http.Cookie{c}, nil, "")
	if rows.code != 200 || strings.Contains(rows.body, "<html") || !strings.Contains(rows.body, "health:unhealthy") || rows.header.Get("X-Collected") == "" {
		t.Fatalf("rows fragment after the change: %d %v %s", rows.code, rows.header, rows.body)
	}
	state := e.do(t, "GET", "/apps/web?part=state", []*http.Cookie{c}, nil, "")
	if state.code != 200 || strings.Contains(state.body, "<html") || !strings.Contains(state.body, ">Unhealthy<") {
		t.Fatalf("state fragment after the change: %d %s", state.code, state.body)
	}
	e.collect(t)
	if ev, _ := s.next(t, 5*time.Second); ev.name != "collected" || !strings.Contains(ev.data, `"changed":null`) {
		t.Fatalf("a collect with no change: %+v, want a collected event", ev)
	}
	select {
	case l := <-s.lines:
		if strings.HasPrefix(l, "event: change") {
			rest := []string{l}
			for i := 0; i < 3; i++ {
				rest = append(rest, <-s.lines)
			}
			t.Fatalf("a collect with no change pushed %q", rest)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

func TestEventsResumeFromLastEventID(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	e.setHealth("Unhealthy")
	e.collect(t)
	h := http.Header{}
	h.Set("Last-Event-ID", "1")
	s := e.openEventsAt(t, "/events", h, []*http.Cookie{c})
	ev, _ := s.next(t, 5*time.Second)
	if ev.name != "change" || ev.id != itoa(int(e.backend.Collector.Version())) {
		t.Fatalf("resync: %+v, version %d", ev, e.backend.Collector.Version())
	}
}

var bodyVersion = regexp.MustCompile(`<body data-version="([0-9]+)">`)

func (e *dashEnv) draw(t *testing.T, path string, c *http.Cookie) string {
	t.Helper()
	r := e.do(t, "GET", path, []*http.Cookie{c}, nil, "")
	m := bodyVersion.FindStringSubmatch(r.body)
	if r.code != 200 || m == nil {
		t.Fatalf("%s does not say which version it shows: %d %s", path, r.code, r.body)
	}
	return m[1]
}

func TestAPageGetsTheChangeCollectedBeforeItsStreamOpens(t *testing.T) {
	t.Parallel()
	list := azfake.GroupPath + "/providers/Microsoft.App/containerApps"
	for _, tc := range []struct {
		name, page, part, want string
		change                 func(*dashEnv, *fakeSandboxGroup)
	}{
		{"rows", "/", "/?part=rows&f=", "health:unhealthy", func(e *dashEnv, _ *fakeSandboxGroup) { e.setHealth("Unhealthy") }},
		{"state", "/apps/web", "/apps/web?part=state", ">Unhealthy<", func(e *dashEnv, _ *fakeSandboxGroup) { e.setHealth("Unhealthy") }},
		{"sandboxes", "/", "/?part=sandboxes", "<td>Stopped</td>", func(_ *dashEnv, f *fakeSandboxGroup) { f.items["sandboxes/foreign"]["state"] = "Stopped" }},
		{"state of a sandbox", "/apps/hello", "/apps/hello?part=state", ">Stopped<", func(_ *dashEnv, f *fakeSandboxGroup) { f.items["sandboxes/box-1"]["state"] = "Stopped" }},
		{"app gone", "/apps/web", "/apps/web?part=state", "app web not found in env dev", func(e *dashEnv, _ *fakeSandboxGroup) { e.az.ARM[list] = `{"value":[]}` }},
		{"sandbox gone", "/apps/hello", "/apps/hello?part=state", "app hello not found in env dev", func(_ *dashEnv, f *fakeSandboxGroup) { delete(f.items, "sandboxes/box-1") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f := dashboardWithSandbox(t)
			c, _ := e.session(t)
			shown := e.draw(t, tc.page, c)
			f.mu.Lock()
			tc.change(e, f)
			f.mu.Unlock()
			e.collect(t)
			s := e.openEventsAt(t, "/events?since="+shown, nil, []*http.Cookie{c})
			if ev, _ := s.next(t, 5*time.Second); ev.name != "change" || ev.id == shown {
				t.Fatalf("a page of version %s got %+v", shown, ev)
			}
			if r := e.do(t, "GET", tc.part, []*http.Cookie{c}, nil, ""); r.code != 200 || strings.Contains(r.body, "<html") || !strings.Contains(r.body, tc.want) {
				t.Fatalf("%s: %d lacks %q: %s", tc.part, r.code, tc.want, r.body)
			}
		})
	}
}

func TestAPageHearsThatTheOnlyAppIsGone(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	shown := e.draw(t, "/apps/web", c)
	e.az.ARM[azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = `{"value":[]}`
	e.collect(t)
	s := e.openEventsAt(t, "/events?since="+shown, nil, []*http.Cookie{c})
	if ev, _ := s.next(t, 5*time.Second); ev.name != "change" {
		t.Fatalf("the only app is gone: %+v", ev)
	}
}

func TestANewestPageGetsNoChange(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	for _, path := range []string{"/events", "/events?since=" + e.draw(t, "/", c), "/events?since=" + e.draw(t, "/apps/web", c)} {
		s := e.openEventsAt(t, path, nil, []*http.Cookie{c})
		heard, collecting := make(chan struct{}), sync.WaitGroup{}
		collecting.Go(func() {
			for {
				select {
				case <-heard:
					return
				case <-time.After(10 * time.Millisecond):
					e.backend.Collector.Kick("test")
				}
			}
		})
		stop := sync.OnceFunc(func() { close(heard); collecting.Wait() })
		t.Cleanup(stop)
		if ev, _ := s.next(t, 10*time.Second); ev.name != "collected" {
			t.Fatalf("%s of the newest version got %+v", path, ev)
		}
		stop()
	}
}

func TestAPageNewerThanTheServerGetsAChange(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	version := itoa(int(e.backend.Collector.Version()))
	s := e.openEventsAt(t, "/events?since=99", nil, []*http.Cookie{c})
	if ev, _ := s.next(t, 5*time.Second); ev.name != "change" || ev.id != version {
		t.Fatalf("a page of an earlier server: %+v, want version %s", ev, version)
	}
	h := http.Header{}
	h.Set("Last-Event-ID", "99")
	s = e.openEventsAt(t, "/events?since="+version, h, []*http.Cookie{c})
	if ev, _ := s.next(t, 5*time.Second); ev.name != "change" || ev.id != version {
		t.Fatalf("a stream that opens again on a new server: %+v, want version %s", ev, version)
	}
}

func TestEventsKeepAliveAndOutliveTheWriteTimeout(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	e.ui.Front.KeepAlive = 50 * time.Millisecond
	srv := httptest.NewUnstartedServer(e.server.Handler())
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	c, _ := e.session(t)
	e.srv = srv
	s := e.openWatched(t, nil, []*http.Cookie{c})
	limit, comments := time.After(30*time.Second), 0
	for start := time.Now(); comments < 3 || time.Since(start) < 500*time.Millisecond; {
		select {
		case l, ok := <-s.lines:
			if !ok {
				t.Fatalf("the event stream closed after %s", time.Since(start))
			}
			if strings.HasPrefix(l, ":") {
				comments++
			}
		case <-limit:
			t.Fatalf("%d keep-alives in 30s", comments)
		}
	}
	e.setHealth("Unhealthy")
	e.collect(t)
	if ev, _ := s.next(t, 5*time.Second); ev.name != "change" {
		t.Fatalf("after 500ms past a 200ms write timeout: %+v", ev)
	}
}

func TestEventsNeedSignIn(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	if r := e.do(t, "GET", "/events", nil, nil, ""); r.code != http.StatusSeeOther {
		t.Fatalf("signed-out events: %d", r.code)
	}
	if r := e.doHeaders(t, "GET", "/events", nil, nil, bearer("wrong-"+testAgentKey)); r.code != http.StatusUnauthorized {
		t.Fatalf("wrong key events: %d", r.code)
	}
	s := e.openWatched(t, bearer(testAgentKey), nil)
	e.setHealth("Unhealthy")
	e.collect(t)
	if ev, _ := s.next(t, 5*time.Second); ev.name != "change" {
		t.Fatalf("agent key change: %+v", ev)
	}
}

func refreshReq(e *dashEnv, t *testing.T, h http.Header, cookies []*http.Cookie, form url.Values) reply {
	if h == nil {
		h = http.Header{}
	}
	h.Set("Accept", "application/json")
	return e.doHeaders(t, "POST", "/refresh", cookies, form, h)
}

func TestRefreshStartsOneCollect(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, csrf := e.session(t)
	e.backend.Collector.Gap = time.Hour
	e.backend.Collector.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	before := len(e.store.Collections())
	var wg sync.WaitGroup
	ids := make(chan string, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := refreshReq(e, t, nil, []*http.Cookie{c}, url.Values{"csrf": {csrf}})
			if r.code != http.StatusAccepted {
				t.Errorf("refresh: %d %s", r.code, r.body)
			}
			ids <- r.body
		}()
	}
	wg.Wait()
	close(ids)
	distinct := map[uint64]bool{}
	for b := range ids {
		var rep struct {
			CollectID uint64 `json:"collect_id"`
		}
		_ = json.Unmarshal([]byte(b), &rep)
		distinct[rep.CollectID] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for id := range distinct {
		e.backend.Collector.Wait(ctx, id)
	}
	if n := len(e.store.Collections()) - before; n != 1 || len(distinct) != 1 {
		t.Fatalf("20 refreshes ran %d collects with ids %v, want exactly 1", n, distinct)
	}
	r := e.do(t, "POST", "/refresh", []*http.Cookie{c}, url.Values{"csrf": {csrf}, "back": {"/apps/web"}}, "")
	if r.code != http.StatusSeeOther || r.header.Get("Location") != "/apps/web" {
		t.Fatalf("form refresh: %d %s", r.code, r.header.Get("Location"))
	}
	for _, back := range []string{"//evil.example/", "https://evil.example/", "", "/\\evil"} {
		r := e.do(t, "POST", "/refresh", []*http.Cookie{c}, url.Values{"csrf": {csrf}, "back": {back}}, "")
		if r.header.Get("Location") != "/" {
			t.Errorf("back %q redirected to %s", back, r.header.Get("Location"))
		}
	}
}

func TestRefreshRefused(t *testing.T) {
	t.Parallel()
	e := agentDashboard(t, testAgentKey)
	c, csrf := e.session(t)
	if r := refreshReq(e, t, nil, []*http.Cookie{c}, url.Values{"csrf": {"wrong"}}); r.code != http.StatusForbidden {
		t.Fatalf("bad csrf: %d", r.code)
	}
	h := http.Header{}
	h.Set("Origin", "https://evil.example")
	if r := refreshReq(e, t, h, []*http.Cookie{c}, url.Values{"csrf": {csrf}}); r.code != http.StatusForbidden {
		t.Fatalf("cross origin: %d", r.code)
	}
	if r := refreshReq(e, t, nil, nil, url.Values{}); r.code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", r.code)
	}
	if r := refreshReq(e, t, bearer("wrong-"+testAgentKey), nil, nil); r.code != http.StatusUnauthorized {
		t.Fatalf("wrong key: %d", r.code)
	}
	if r := refreshReq(e, t, bearer(testAgentKey), nil, nil); r.code != http.StatusAccepted || !strings.Contains(r.body, "collect_id") {
		t.Fatalf("agent key refresh: %d %s", r.code, r.body)
	}
	if r := e.doHeaders(t, "POST", "/apps/web/start", nil, url.Values{}, bearer(testAgentKey)); r.code != http.StatusForbidden {
		t.Fatalf("agent key start: %d", r.code)
	}
}

func TestPagesDoNotWaitOnAzure(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	before := len(e.az.Seen())
	for _, p := range []string{"/", "/?part=rows", "/apps/web", "/apps/web?part=state"} {
		if r := e.do(t, "GET", p, []*http.Cookie{c}, nil, ""); r.code != 200 {
			t.Fatalf("%s: %d", p, r.code)
		}
	}
	if n := len(e.az.Seen()) - before; n != 0 {
		t.Fatalf("page loads made %d Azure requests: %v", n, e.az.Seen()[before:])
	}
}

func TestPagesServeFromCacheWhenAzureFails(t *testing.T) {
	t.Parallel()
	e := newDashboard(t)
	c, _ := e.session(t)
	e.az.Fail["GET "+azfake.GroupPath+"/providers/Microsoft.App/containerApps"] = http.StatusServiceUnavailable
	e.collect(t)
	home := e.do(t, "GET", "/", []*http.Cookie{c}, nil, "")
	if home.code != 200 || !strings.Contains(home.body, `href="/apps/web"`) || !strings.Contains(home.body, `data-testid="stale"`) {
		t.Fatalf("apps page with Azure down: %d %s", home.code, home.body)
	}
	if r := e.do(t, "GET", "/apps/web", []*http.Cookie{c}, nil, ""); r.code != 200 || !strings.Contains(r.body, "web--r2") {
		t.Fatalf("app page with Azure down: %d", r.code)
	}
}
