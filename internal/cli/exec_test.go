package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/auth"
)

type fakeExecServer struct {
	mu       sync.Mutex
	srv      *httptest.Server
	throttle int
	notReady int
	noToken  int
	noStart  int
	opened   int
	mode     string
	query    string
	token    string
	frames   []string
	endCode  string
}

var nonceRe = regexp.MustCompile(`__SHIPELLE_BEGIN_ ([0-9a-f]+);`)

func newFakeExecServer(t *testing.T, mode string) *fakeExecServer {
	f := &fakeExecServer{mode: mode, endCode: "3"}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/apps/ghost/exec" {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"app ghost not found in env dev"}`))
			return
		}
		if r.URL.Path != "/v1/apps/web/exec" {
			w.WriteHeader(400)
			return
		}
		f.mu.Lock()
		if f.throttle > 0 {
			f.throttle--
			f.mu.Unlock()
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"error":"Azure is throttling exec sessions for app web (status 429); try again in 45s"}`))
			return
		}
		if f.notReady > 0 {
			f.notReady--
			f.mu.Unlock()
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":"replica web--r2-a of revision web--r2 is not ready yet (Activating): it may be restarting after a deploy; try again in a few seconds"}`))
			return
		}
		if f.noToken > 0 {
			f.noToken--
			f.mu.Unlock()
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":"Azure could not issue an exec token for app web (409 ErrorGeneratingAuthToken) after 4 tries; try again in 5s","code":"exec_token"}`))
			return
		}
		f.opened++
		closeEarly := f.noStart > 0
		if closeEarly {
			f.noStart--
		}
		f.mu.Unlock()
		f.mu.Lock()
		f.query, f.token = r.URL.RawQuery, r.Header.Get("Authorization")
		f.mu.Unlock()
		w.Header().Set("X-Shipelle-Revision", "web--r2")
		w.Header().Set("X-Shipelle-Replica", "web--r2-a")
		w.Header().Set("X-Shipelle-Container", "web")
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		out := func(stream byte, s string) {
			_ = c.Write(ctx, websocket.MessageBinary, append([]byte{0, stream}, s...))
		}
		_ = c.Write(ctx, websocket.MessageBinary, append([]byte{1}, "Successfully connected to container"...))
		if closeEarly {
			_ = c.Close(websocket.StatusNormalClosure, "")
			return
		}
		var resized atomic.Bool
		time.AfterFunc(30*time.Second, func() {
			if !resized.Load() {
				_ = c.Close(websocket.StatusNormalClosure, "the console never got a terminal size")
			}
		})
		handle := func(in string) bool {
			switch f.mode {
			case "tty":
				m := nonceRe.FindStringSubmatch(in)
				if m == nil {
					return false
				}
				n := m[1]
				out(1, "# "+strings.ReplaceAll(in, "\n", "\r\n"))
				out(1, "__SHIPELLE_BEG")
				out(1, "IN_"+n+"\r\nhello\r\n")
				out(2, "warn: it's fine\r\n")
				out(1, "world\r\n__SHIPELLE_EN")
				out(1, "D_"+n+" "+f.endCode+"\r\n# ")
				_ = c.Close(websocket.StatusNormalClosure, "")
				return true
			case "noend":
				m := nonceRe.FindStringSubmatch(in)
				out(1, "__SHIPELLE_BEGIN_"+m[1]+"\nhalf")
				_ = c.Close(websocket.StatusNormalClosure, "")
				return true
			case "cut":
				m := nonceRe.FindStringSubmatch(in)
				out(1, "__SHIPELLE_BEGIN_"+m[1]+"\nhalf")
				_ = c.Write(ctx, websocket.MessageBinary, append([]byte{2}, "container was terminated"...))
				_ = c.Close(websocket.StatusNormalClosure, "")
				return true
			case "echo":
				if strings.Contains(in, "exit") {
					_ = c.Write(ctx, websocket.MessageBinary, append([]byte{2}, "container went away"...))
					_ = c.Close(websocket.StatusNormalClosure, "")
					return true
				}
				out(1, "got:"+in)
				out(2, "err:"+in)
			}
			return false
		}
		var held []string
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			f.mu.Lock()
			f.frames = append(f.frames, string(b))
			f.mu.Unlock()
			if len(b) >= 2 && b[0] == 0 && b[1] == 4 {
				resized.Store(true)
				for _, in := range held {
					if handle(in) {
						return
					}
				}
				held = nil
				continue
			}
			if len(b) < 2 || b[1] != 0 {
				continue
			}
			if !resized.Load() {
				held = append(held, string(b[2:]))
				continue
			}
			if handle(string(b[2:])) {
				return
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeExecServer) deps(stdin io.Reader) deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL}
	return deps{
		stdin:         stdin,
		http:          f.srv.Client(),
		getenv:        func(k string) string { return env[k] },
		stdinTerminal: func() bool { return false },
		serverTokens: func() (auth.TokenSource, error) {
			return auth.Static("server-token"), nil
		},
	}
}

func (f *fakeExecServer) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.frames...)
}

func TestExecCommand(t *testing.T) {
	f := newFakeExecServer(t, "tty")
	code, out, errOut := runCmd(f.deps(strings.NewReader("")), "exec", "web", "--", "echo", "hello world", "it's")
	if code != 3 {
		t.Fatalf("exit code %d, want 3 (stderr %q)", code, errOut)
	}
	if out != "hello\nwarn: it's fine\nworld\n" {
		t.Fatalf("output %q", out)
	}
	if strings.Contains(out, "__SHIPELLE_") || strings.Contains(out, "stty") || strings.Contains(out, "# ") {
		t.Fatalf("echo, prompt or markers leaked: %q", out)
	}
	sent := f.sent()
	if len(sent) != 2 || sent[0] != "\x00\x04{\"Width\": 200, \"Height\": 50}" || !strings.HasPrefix(sent[1], "\x00\x00stty -echo") || !strings.Contains(sent[1], `(echo 'hello world' 'it'\''s')`) {
		t.Fatalf("command frame %q", sent)
	}
	if f.token != "Bearer server-token" || f.query != "" {
		t.Fatalf("handshake token %q query %q", f.token, f.query)
	}
	f.endCode = "0"
	if code, out, _ := runCmd(f.deps(strings.NewReader("")), "exec", "web", "--", "true"); code != 0 || out != "hello\nwarn: it's fine\nworld\n" {
		t.Fatalf("exit 0: %d %q", code, out)
	}
}

func TestExecNamesOnlyAnotherShellInTheQuery(t *testing.T) {
	f := newFakeExecServer(t, "tty")
	f.endCode = "0"
	for _, c := range []struct {
		flags []string
		query string
	}{
		{nil, ""},
		{[]string{"--shell", "/bin/sh"}, ""},
		{[]string{"--shell", "/bin/bash"}, "command=%2Fbin%2Fbash"},
		{[]string{"--replica", "web--r2-a", "--container", "web"}, "container=web&replica=web--r2-a"},
		{[]string{"--replica", "web--r2-a", "--container", "web", "--shell", "/bin/bash"}, "command=%2Fbin%2Fbash&container=web&replica=web--r2-a"},
	} {
		args := append(append([]string{"exec", "web"}, c.flags...), "--", "true")
		if code, _, errOut := runCmd(f.deps(strings.NewReader("")), args...); code != 0 || f.query != c.query {
			t.Errorf("%v: %d %q, query %q, want %q", c.flags, code, errOut, f.query, c.query)
		}
	}
}

func TestInstallSaysWhichShellAFirewallSees(t *testing.T) {
	b, err := os.ReadFile("../../docs/install.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(b), "\n## 13. Behind a firewall\n")
	for _, want := range []string{"`shipelle exec` needs no exception for the default shell, `/bin/sh`", "Another shell, such as `--shell /bin/bash`, is still in the query, so the firewall may refuse it"} {
		if !strings.Contains(section, want) {
			t.Errorf("Behind a firewall lacks %q", want)
		}
	}
}

func TestExecCommandJSON(t *testing.T) {
	f := newFakeExecServer(t, "tty")
	code, out, _ := runCmd(f.deps(strings.NewReader("")), "exec", "web", "--json", "--replica", "web--r2-a", "--", "ls")
	if code != 3 {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{`"exit_code": 3`, `"output": "hello\nwarn: it's fine\nworld\n"`, `"replica": "web--r2-a"`, `"revision": "web--r2"`, `"env": "dev"`, `"command": [`} {
		if !strings.Contains(out, want) {
			t.Errorf("json lacks %s: %s", want, out)
		}
	}
	if !strings.Contains(f.query, "replica=web--r2-a") {
		t.Fatalf("query %q", f.query)
	}
}

func TestExecNoEndMarker(t *testing.T) {
	f := newFakeExecServer(t, "noend")
	code, _, errOut := runCmd(f.deps(strings.NewReader("")), "exec", "web", "--", "sleep", "100")
	if code != 1 || !strings.Contains(errOut, "the session ended while the command ran (the replica stopped or restarted); its exit code is unknown") || f.opened != 1 {
		t.Fatalf("%d %q opened %d", code, errOut, f.opened)
	}
}

func TestExecCutCarriesReplicaError(t *testing.T) {
	f := newFakeExecServer(t, "cut")
	code, _, errOut := runCmd(f.deps(strings.NewReader("")), "exec", "web", "--", "sleep", "100")
	if code != 1 || f.opened != 1 || !strings.Contains(errOut, "shipelle: replica error: container was terminated") || !strings.Contains(errOut, "its exit code is unknown (the replica said: container was terminated)") {
		t.Fatalf("%d %q opened %d", code, errOut, f.opened)
	}
}

func recordWaits(d deps) (deps, *[]time.Duration) {
	var waits []time.Duration
	d.wait = func(_ context.Context, w time.Duration) bool {
		waits = append(waits, w)
		return true
	}
	return d, &waits
}

func TestExecNeverStartedRetriesOnce(t *testing.T) {
	f := newFakeExecServer(t, "tty")
	f.noStart = 1
	d, waits := recordWaits(f.deps(strings.NewReader("")))
	code, out, errOut := runCmd(d, "exec", "web", "--", "echo", "hi")
	if code != 3 || !strings.Contains(out, "hello") || f.opened != 2 || len(*waits) != 1 || (*waits)[0] != 5*time.Second {
		t.Fatalf("%d %q %q opened %d waits %v", code, out, errOut, f.opened, *waits)
	}
	if !strings.Contains(errOut, "closed the exec session before the command started (it may be restarting after a deploy); retrying in 5s") {
		t.Fatalf("message: %q", errOut)
	}
	g := newFakeExecServer(t, "tty")
	g.noStart = 5
	d, _ = recordWaits(g.deps(strings.NewReader("")))
	code, _, errOut = runCmd(d, "exec", "web", "--", "echo", "hi")
	if code != 1 || g.opened != 2 || !strings.HasSuffix(errOut, "before the command started (it may be restarting after a deploy): try again in a few seconds\n") {
		t.Fatalf("gave up: %d %q opened %d", code, errOut, g.opened)
	}
}

func TestExecThrottledRetries(t *testing.T) {
	f := newFakeExecServer(t, "tty")
	f.throttle = 5
	d, waits := recordWaits(f.deps(strings.NewReader("")))
	code, out, errOut := runCmd(d, "exec", "web", "--", "echo", "hi")
	if code != 3 || !strings.Contains(out, "hello") || len(*waits) != 5 || (*waits)[0] != 30*time.Second {
		t.Fatalf("%d %q %q waits %v", code, out, errOut, *waits)
	}
	if !strings.Contains(errOut, "shipelle: exec throttled by Azure, retrying in 30s (try 2/6)") || !strings.Contains(errOut, "(try 6/6)") {
		t.Fatalf("retry lines: %q", errOut)
	}
	g := newFakeExecServer(t, "tty")
	g.throttle = 10
	d, waits = recordWaits(g.deps(strings.NewReader("")))
	code, _, errOut = runCmd(d, "exec", "web", "--", "echo", "hi")
	if code != 1 || len(*waits) != 5 || g.opened != 0 || !strings.Contains(errOut, "Azure is throttling exec sessions for app web (status 429); try again in 45s") || strings.Contains(errOut, "could not open") {
		t.Fatalf("exhausted: %d %q waits %v", code, errOut, *waits)
	}
}

func TestExecNotReadyRetries(t *testing.T) {
	f := newFakeExecServer(t, "tty")
	f.notReady = 1
	d, waits := recordWaits(f.deps(strings.NewReader("")))
	code, _, errOut := runCmd(d, "exec", "web", "--", "echo", "hi")
	if code != 3 || len(*waits) != 1 || (*waits)[0] != 5*time.Second || !strings.Contains(errOut, "shipelle: replica not ready, retrying in 5s (try 2/3)") {
		t.Fatalf("%d %q waits %v", code, errOut, *waits)
	}
}

func TestExecMarkers(t *testing.T) {
	for in, want := range map[string]string{
		"ls":           "ls",
		"/var/log":     "/var/log",
		"a=b":          "a=b",
		"hello world":  "'hello world'",
		"it's":         `'it'\''s'`,
		"$HOME":        "'$HOME'",
		"a;rm -rf /":   "'a;rm -rf /'",
		"":             "''",
		"`id`":         "'`id`'",
		"x\ny":         "'x\ny'",
		"--flag=value": "--flag=value",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
	line := commandLine("abc123", []string{"echo", "hi there"})
	if strings.Contains(line, "__SHIPELLE_BEGIN_abc123") || strings.Contains(line, "__SHIPELLE_END_abc123") {
		t.Fatalf("the sent line must not contain a whole marker, or its echo would match: %q", line)
	}
	if !strings.HasSuffix(line, "; exit\n") || !strings.Contains(line, "(echo 'hi there')") {
		t.Fatalf("line %q", line)
	}
	var out bytes.Buffer
	mf := newMarkerFilter("abc123", &out)
	for _, chunk := range []string{"__SHIPELLE_BEGIN_ abc123 echo\r\n", "__SHIPELLE_BEGIN_abc", "123\r\n", "a\r", "\nb", "__SHIPELLE_END_abc123 ", "42", "\r\n"} {
		mf.write([]byte(chunk))
	}
	if !mf.done || mf.code != 42 || out.String() != "a\nb" {
		t.Fatalf("filter done=%v code=%d out=%q", mf.done, mf.code, out.String())
	}
}

func TestExecInteractive(t *testing.T) {
	f := newFakeExecServer(t, "echo")
	code, out, errOut := runCmd(f.deps(strings.NewReader("ls\n")), "exec", "web")
	if code != 1 {
		t.Fatalf("an error frame from the replica must set exit 1, got %d", code)
	}
	if out != "got:ls\n" || !strings.Contains(errOut, "err:ls\n") {
		t.Fatalf("stdout %q stderr %q", out, errOut)
	}
	if !strings.Contains(errOut, "shipelle: Successfully connected to container") || !strings.Contains(errOut, "shipelle: replica error: container went away") {
		t.Fatalf("info and error frames: %q", errOut)
	}
	sent := f.sent()
	if len(sent) != 3 || sent[0] != "\x00\x04{\"Width\": 80, \"Height\": 24}" || sent[1] != "\x00\x00ls\n" || sent[2] != "\x00\x00\nexit\n" {
		t.Fatalf("piped stdin relayed as %q; a default terminal size first, and at EOF dev sends exit", sent)
	}
}

func TestExecInteractiveTerminal(t *testing.T) {
	f := newFakeExecServer(t, "echo")
	d := f.deps(strings.NewReader("exit\n"))
	restored := false
	d.stdinTerminal = func() bool { return true }
	d.rawTerminal = func() (func(), int, int, error) { return func() { restored = true }, 120, 40, nil }
	runCmd(d, "exec", "web", "--shell", "/bin/bash")
	sent := f.sent()
	if len(sent) < 2 || sent[0] != "\x00\x04{\"Width\": 120, \"Height\": 40}" || sent[1] != "\x00\x00exit\n" {
		t.Fatalf("frames %q", sent)
	}
	if !restored {
		t.Fatal("the terminal was not restored")
	}
	if f.query != "command=%2Fbin%2Fbash" {
		t.Fatalf("query %q", f.query)
	}
}

func TestExecErrors(t *testing.T) {
	f := newFakeExecServer(t, "echo")
	if code, _, errOut := runCmd(f.deps(strings.NewReader("")), "exec", "ghost", "--", "ls"); code != 1 || !strings.Contains(errOut, "app ghost not found in env dev") {
		t.Fatalf("ghost: %d %q", code, errOut)
	}
	for _, args := range [][]string{{"exec"}, {"exec", "web", "--"}, {"exec", "web", "--json"}, {"exec", "Bad_App", "--", "ls"}, {"exec", "web", "extra", "--", "ls"}} {
		if code, _, _ := runCmd(f.deps(strings.NewReader("")), args...); code != 2 {
			t.Errorf("%v: %d, want 2", args, code)
		}
	}
}

func TestExecTokenRetries(t *testing.T) {
	f := newFakeExecServer(t, "tty")
	f.noToken = 1
	d, waits := recordWaits(f.deps(strings.NewReader("")))
	code, _, errOut := runCmd(d, "exec", "web", "--", "echo", "hi")
	if code != 3 || len(*waits) != 1 || (*waits)[0] != 5*time.Second || !strings.Contains(errOut, "shipelle: Azure could not issue an exec token, retrying in 5s (try 2/3)") {
		t.Fatalf("%d %q waits %v", code, errOut, *waits)
	}
}
