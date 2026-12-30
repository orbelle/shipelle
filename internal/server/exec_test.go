package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/arm"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *lockedBuffer) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Reset()
}

type fakeACA struct {
	mu         sync.Mutex
	replicas   []any
	execStatus int
	retryAfter string
	execHeader map[string]string
	execBody   string
	apps       string
	jobs       string
	tokenFails int
	tokenCode  string
	tokenCalls int
	srv        *httptest.Server
	execPath   string
	command    string
	frames     [][]byte
	done       chan struct{}
}

func (f *fakeACA) received() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte{}, f.frames...)
}

func newFakeACA(t *testing.T) *fakeACA {
	f := &fakeACA{done: make(chan struct{}, 8)}
	appsPrefix := armRG + "/providers/Microsoft.App/containerApps/"
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, armRG+"/containerApps/") && strings.HasSuffix(r.URL.Path, "/exec") {
			f.exec(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer arm-tok" || r.URL.Query().Get("api-version") != appsAPI {
			w.WriteHeader(401)
			return
		}
		for path, list := range map[string]string{strings.TrimSuffix(appsPrefix, "/"): f.apps, armRG + jobsPath: f.jobs} {
			if r.Method == "GET" && r.URL.Path == path && list != "" {
				_, _ = w.Write([]byte(list))
				return
			}
		}
		rel, ok := strings.CutPrefix(r.URL.Path, appsPrefix)
		if !ok {
			w.WriteHeader(404)
			return
		}
		endpoint := f.srv.URL + armRG + "/containerApps/web/revisions/web--r2/replicas/x/containers/web/logstream"
		switch {
		case r.Method == "GET" && rel == "web":
			_, _ = w.Write([]byte(`{"tags":{"ManagedBy":"shipelle"},"properties":{"latestReadyRevisionName":"web--r2"}}`))
		case r.Method == "GET" && rel == "down":
			_, _ = w.Write([]byte(`{"tags":{"ManagedBy":"shipelle"},"properties":{"latestReadyRevisionName":""}}`))
		case r.Method == "GET" && rel == "web/revisions/web--r2/replicas" && f.replicas != nil:
			f.mu.Lock()
			reps := f.replicas
			f.mu.Unlock()
			for _, rep := range reps {
				for _, c := range rep.(map[string]any)["properties"].(map[string]any)["containers"].([]any) {
					c.(map[string]any)["logStreamEndpoint"] = endpoint
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"value": reps})
		case r.Method == "GET" && rel == "web/revisions/web--r2/replicas":
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{
				map[string]any{"name": "web--r2-a", "properties": map[string]any{"containers": []any{
					map[string]string{"name": "web", "logStreamEndpoint": endpoint},
					map[string]string{"name": "sidecar", "logStreamEndpoint": endpoint},
				}}},
				map[string]any{"name": "web--r2-b", "properties": map[string]any{"containers": []any{
					map[string]string{"name": "web", "logStreamEndpoint": endpoint},
				}}},
			}})
		case r.Method == "POST" && rel == "web/getAuthToken":
			f.mu.Lock()
			f.tokenCalls++
			failing := f.tokenFails != 0
			if f.tokenFails > 0 {
				f.tokenFails--
			}
			f.mu.Unlock()
			if failing {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":{"code":"` + f.tokenCode + `","message":"Failed to generate auth token"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"properties":{"token":"aca-tok"}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeACA) exec(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer aca-tok" {
		w.WriteHeader(401)
		return
	}
	f.mu.Lock()
	if f.execStatus != 0 {
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		for k, v := range f.execHeader {
			w.Header().Set(k, v)
		}
		w.WriteHeader(f.execStatus)
		_, _ = w.Write([]byte(f.execBody))
		f.mu.Unlock()
		return
	}
	f.execPath, f.command = r.URL.Path, r.URL.Query().Get("command")
	f.mu.Unlock()
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { f.done <- struct{}{} }()
	defer c.CloseNow()
	ctx := r.Context()
	_ = c.Write(ctx, websocket.MessageBinary, append([]byte{1}, "Successfully connected to container"...))
	resized := false
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.frames = append(f.frames, b)
		f.mu.Unlock()
		if len(b) >= 2 && b[0] == 0 && b[1] == 4 {
			resized = true
			continue
		}
		if len(b) < 2 || b[1] != 0 || !resized {
			continue
		}
		in := string(b[2:])
		switch in {
		case "bye":
			_ = c.Close(websocket.StatusNormalClosure, "")
			return
		case "err":
			_ = c.Write(ctx, websocket.MessageBinary, append([]byte{0, 2}, "bad"...))
		default:
			_ = c.Write(ctx, websocket.MessageBinary, append([]byte{0, 1}, "out:"+in...))
		}
	}
}

type execEnv struct {
	s    *Server
	is   *issuer
	aca  *fakeACA
	srv  *httptest.Server
	logs *lockedBuffer
}

func newExecAPI(t *testing.T) *execEnv {
	is := newIssuer(t)
	aca := newFakeACA(t)
	logs := &lockedBuffer{}
	cfg := is.config()
	cfg.Subscription, cfg.ResourceGroup = "sub", "rg"
	s := &Server{
		Env:  "dev",
		Auth: NewAuthenticator(cfg, is.srv.Client()),
		ARM:  arm.Client{BaseURL: aca.srv.URL, Scope: Scope(cfg), Tokens: staticTokens("arm-tok"), HTTP: aca.srv.Client()},
		Log:  slog.New(slog.NewJSONHandler(logs, nil)),

		TokenWaits: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond},
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &execEnv{s: s, is: is, aca: aca, srv: srv, logs: logs}
}

func (e *execEnv) dial(t *testing.T, query string) (*websocket.Conn, *http.Response) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tok := e.is.sign("k1", claims(nil))
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/apps/web/exec"+query, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}, ClientHeader: []string{"v1.0.0"}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c, resp
}

func readFrame(t *testing.T, c *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return b
}

func writeFrame(t *testing.T, c *websocket.Conn, b ...byte) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageBinary, b); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func (e *execEnv) waitLog(t *testing.T, s string) string {
	t.Helper()
	for i := 0; i < 200; i++ {
		if l := e.logs.String(); strings.Contains(l, s) {
			return l
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("log never had %q: %s", s, e.logs.String())
	return ""
}

func TestExecRelay(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	c, resp := e.dial(t, "")
	defer c.CloseNow()
	if resp.Header.Get("X-Shipelle-Replica") != "web--r2-a" || resp.Header.Get("X-Shipelle-Revision") != "web--r2" || resp.Header.Get("X-Shipelle-Container") != "web" {
		t.Fatalf("headers %v", resp.Header)
	}
	if b := readFrame(t, c); b[0] != 1 || !strings.Contains(string(b[1:]), "connected") {
		t.Fatalf("info frame %q", b)
	}
	writeFrame(t, c, append([]byte{0, 0}, "hi"...)...)
	if b := readFrame(t, c); string(b) != "\x00\x01out:hi" {
		t.Fatalf("stdout frame %q", b)
	}
	writeFrame(t, c, append([]byte{9, 9}, "drop"...)...)
	writeFrame(t, c, append([]byte{0, 1}, "drop"...)...)
	writeFrame(t, c, append([]byte{0, 4}, `{"Width": 80, "Height": 24}`...)...)
	writeFrame(t, c, append([]byte{0, 0}, "err"...)...)
	if b := readFrame(t, c); string(b) != "\x00\x02bad" {
		t.Fatalf("stderr frame %q", b)
	}
	writeFrame(t, c, append([]byte{0, 0}, "bye"...)...)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("want a normal close when the replica ends, got %v", err)
	}
	var got []string
	for _, f := range e.aca.received() {
		got = append(got, string(f))
	}
	want := []string{"\x00\x04{\"Width\": 80, \"Height\": 24}", "\x00\x00hi", "\x00\x04{\"Width\": 80, \"Height\": 24}", "\x00\x00err", "\x00\x00bye"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("upstream frames %q, want %q", got, want)
	}
	e.aca.mu.Lock()
	defer e.aca.mu.Unlock()
	if e.aca.command != "/bin/sh" || e.aca.execPath != armRG+"/containerApps/web/revisions/web--r2/replicas/web--r2-a/containers/web/exec" {
		t.Fatalf("upstream %s command %q", e.aca.execPath, e.aca.command)
	}
}

func TestExecNamedTarget(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	c, resp := e.dial(t, "?replica=web--r2-b&command=/bin/bash")
	defer c.CloseNow()
	readFrame(t, c)
	if resp.Header.Get("X-Shipelle-Replica") != "web--r2-b" {
		t.Fatalf("replica header %q", resp.Header.Get("X-Shipelle-Replica"))
	}
	c2, resp2 := e.dial(t, "?container=sidecar")
	defer c2.CloseNow()
	readFrame(t, c2)
	if resp2.Header.Get("X-Shipelle-Container") != "sidecar" {
		t.Fatalf("container header %q", resp2.Header.Get("X-Shipelle-Container"))
	}
	e.aca.mu.Lock()
	defer e.aca.mu.Unlock()
	if !strings.Contains(e.aca.execPath, "/replicas/web--r2-a/containers/sidecar/exec") {
		t.Fatalf("upstream path %s", e.aca.execPath)
	}
}

func TestExecResolve(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	good := e.is.sign("k1", claims(nil))
	outsider := e.is.sign("k1", claims(outsider))
	cases := []struct {
		name, path, tok string
		status          int
		msg             string
	}{
		{"no token", "/v1/apps/web/exec", "", 401, "no bearer"},
		{"outsider", "/v1/apps/web/exec", outsider, 403, "shipelle is only for @example.com"},
		{"unknown app", "/v1/apps/nope/exec", good, 404, "not found"},
		{"no ready revision", "/v1/apps/down/exec", good, 409, "no running replica"},
		{"unknown replica", "/v1/apps/web/exec?replica=web--r9-z", good, 409, "web--r9-z"},
		{"unknown container", "/v1/apps/web/exec?replica=web--r2-b&container=sidecar", good, 400, "no such container"},
		{"command with args", "/v1/apps/web/exec?command=" + "%2Fbin%2Fsh%20-c%20id", good, 400, "absolute path"},
		{"relative command", "/v1/apps/web/exec?command=sh", good, 400, "absolute path"},
		{"dot-dot command", "/v1/apps/web/exec?command=/bin/../sh", good, 400, "absolute path"},
	}
	for _, tc := range cases {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+tc.path, nil)
		req.Header.Set(ClientHeader, "v1.0.0")
		if tc.tok != "" {
			req.Header.Set("Authorization", "Bearer "+tc.tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != tc.status || !strings.Contains(body.Error, tc.msg) {
			t.Errorf("%s: %d %q, want %d containing %q", tc.name, resp.StatusCode, body.Error, tc.status, tc.msg)
		}
	}
	if p := e.aca.received(); len(p) != 0 {
		t.Fatalf("a refused request reached the replica: %q", p)
	}
}

func TestExecAudit(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	c, _ := e.dial(t, "")
	readFrame(t, c)
	writeFrame(t, c, append([]byte{0, 0}, "cat /etc/secret-file"...)...)
	readFrame(t, c)
	_ = c.Close(websocket.StatusNormalClosure, "")
	logs := e.waitLog(t, `"msg":"exec.end"`)
	for _, want := range []string{
		`"msg":"exec.start","caller":"dev@example.com","oid":"oid-dev","env":"dev","app":"web","revision":"web--r2","replica":"web--r2-a","container":"web","command":"/bin/sh"`,
		`"msg":"exec.end","caller":"dev@example.com"`,
		`"ended_by":"client"`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit lacks %s:\n%s", want, logs)
		}
	}
	for _, leaked := range []string{"secret-file", "out:", "aca-tok"} {
		if strings.Contains(logs, leaked) {
			t.Errorf("audit leaked %q:\n%s", leaked, logs)
		}
	}
}

func TestExecServerSendsDefaultResize(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	c, _ := e.dial(t, "")
	defer c.CloseNow()
	readFrame(t, c)
	writeFrame(t, c, append([]byte{0, 0}, "hi"...)...)
	if b := readFrame(t, c); string(b) != "\x00\x01out:hi" {
		t.Fatalf("a client that sends no terminal size gets no output: %q", b)
	}
	got := e.aca.received()
	if len(got) < 2 || string(got[0]) != "\x00\x04{\"Width\": 80, \"Height\": 24}" || string(got[1]) != "\x00\x00hi" {
		t.Fatalf("upstream frames %q: the shipelle server must size the console's terminal before relaying", got)
	}
}

func replica(name, state string, ready bool) map[string]any {
	return map[string]any{"name": name, "properties": map[string]any{"runningState": state, "containers": []any{
		map[string]any{"name": "web", "ready": ready, "runningState": state},
	}}}
}

func (e *execEnv) refused(t *testing.T, query string) (int, string, string) {
	t.Helper()
	tok := e.is.sign("k1", claims(nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/apps/web/exec"+query, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}, ClientHeader: []string{"v1.0.0"}},
	})
	if err == nil || resp == nil {
		t.Fatalf("dial %s was not refused: %v", query, err)
	}
	b := make([]byte, 4096)
	n, _ := resp.Body.Read(b)
	return resp.StatusCode, resp.Header.Get("Retry-After"), string(b[:n])
}

func TestExecPrefersReadyReplica(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	e.aca.replicas = []any{replica("web--r2-a", "NotRunning", false), replica("web--r2-b", "Running", true)}
	c, resp := e.dial(t, "")
	defer c.CloseNow()
	if resp.Header.Get("X-Shipelle-Replica") != "web--r2-b" {
		t.Fatalf("replica %q, want the ready web--r2-b", resp.Header.Get("X-Shipelle-Replica"))
	}
}

func TestExecNotReady(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	e.aca.replicas = []any{replica("web--r2-a", "Running", false)}
	code, retry, body := e.refused(t, "")
	if code != 409 || retry != "5" || !strings.Contains(body, "replica web--r2-a of revision web--r2 is not ready yet (Running)") || !strings.Contains(body, "restarting after a deploy; try again in a few seconds") {
		t.Fatalf("not ready: %d %q %s", code, retry, body)
	}
	e.aca.replicas = []any{replica("web--r2-a", "Running", true), replica("web--r2-b", "NotRunning", false)}
	code, _, body = e.refused(t, "?replica=web--r2-b")
	if code != 409 || !strings.Contains(body, "replica web--r2-b of revision web--r2 is not ready yet (NotRunning)") {
		t.Fatalf("named not ready: %d %s", code, body)
	}
}

func TestExecThrottled(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	e.aca.execStatus = 429
	code, retry, body := e.refused(t, "")
	if code != 429 || retry != "30" || !strings.Contains(body, "Azure is throttling exec sessions for app web (status 429); try again in 30s") {
		t.Fatalf("throttled: %d %q %s", code, retry, body)
	}
	e.aca.retryAfter = "12"
	if code, retry, body := e.refused(t, ""); code != 429 || retry != "12" || !strings.Contains(body, "try again in 12s") {
		t.Fatalf("throttled with Retry-After: %d %q %s", code, retry, body)
	}
	e.aca.execStatus, e.aca.retryAfter = 500, ""
	if code, retry, body := e.refused(t, ""); code != 502 || retry != "" || !strings.Contains(body, "status 500") {
		t.Fatalf("other upstream status: %d %q %s", code, retry, body)
	}
}

func TestExecThrottledLogsUpstream(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	e.aca.execStatus, e.aca.retryAfter = 429, "45"
	e.aca.execHeader = map[string]string{"x-ms-request-id": "req-1", "x-ms-correlation-request-id": "corr-1"}
	e.aca.execBody = `{"error":"too many exec sessions"}` + strings.Repeat("x", 600)
	if code, retry, _ := e.refused(t, ""); code != 429 || retry != "45" {
		t.Fatalf("throttled: %d %q", code, retry)
	}
	var line map[string]any
	for _, l := range strings.Split(e.logs.String(), "\n") {
		if strings.Contains(l, `"upstream_status":429`) {
			if err := json.Unmarshal([]byte(l), &line); err != nil {
				t.Fatal(err)
			}
		}
	}
	if line == nil {
		t.Fatalf("no exec.start line with upstream_status 429 in %s", e.logs.String())
	}
	body, _ := line["body"].(string)
	if line["msg"] != "exec.start" || line["retry_after"] != "45" || line["x_ms_request_id"] != "req-1" || line["x_ms_correlation_request_id"] != "corr-1" ||
		!strings.HasPrefix(body, `{"error":"too many exec sessions"}`) || len(body) != 512 {
		t.Fatalf("log line %v", line)
	}
}

func TestExecTokenRetried(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	e.aca.tokenFails, e.aca.tokenCode = 2, "ErrorGeneratingAuthToken"
	c, _ := e.dial(t, "")
	defer c.CloseNow()
	if b := readFrame(t, c); b[0] != 1 || !strings.Contains(string(b[1:]), "connected") {
		t.Fatalf("info frame %q", b)
	}
	e.aca.mu.Lock()
	calls := e.aca.tokenCalls
	e.aca.mu.Unlock()
	if calls != 3 {
		t.Fatalf("getAuthToken calls %d, want 3", calls)
	}
	e.waitLog(t, "exec.token")
}

func TestExecTokenGivesUp(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	e.aca.tokenFails, e.aca.tokenCode = -1, "ErrorGeneratingAuthToken"
	code, retry, body := e.refused(t, "")
	if code != 409 || retry != "5" || !strings.Contains(body, `"code":"exec_token"`) || !strings.Contains(body, "Azure could not issue an exec token for app web (409 ErrorGeneratingAuthToken) after 4 tries; try again in 5s") {
		t.Fatalf("gave up: %d %q %s", code, retry, body)
	}
	if e.aca.tokenCalls != 4 {
		t.Fatalf("getAuthToken calls %d, want 4", e.aca.tokenCalls)
	}
}

func TestExecTokenOtherConflict(t *testing.T) {
	t.Parallel()
	e := newExecAPI(t)
	e.aca.tokenFails, e.aca.tokenCode = -1, "ContainerAppOperationInProgress"
	code, retry, body := e.refused(t, "")
	if code != 409 || retry != "30" || !strings.Contains(body, "Azure is still applying an earlier change to web") {
		t.Fatalf("other conflict: %d %q %s", code, retry, body)
	}
	if e.aca.tokenCalls != 1 {
		t.Fatalf("getAuthToken calls %d, want 1", e.aca.tokenCalls)
	}
}
