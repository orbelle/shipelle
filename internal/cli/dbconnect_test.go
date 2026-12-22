package cli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	"github.com/orbelle/shipelle/internal/auth"
)

type fakeConnectServer struct {
	mu    sync.Mutex
	srv   *httptest.Server
	got   []byte
	path  string
	token string
	fail  string
}

func newFakeConnectServer(t *testing.T) *fakeConnectServer {
	f := &fakeConnectServer{}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.path, f.token = r.URL.Path, r.Header.Get("Authorization")
		f.mu.Unlock()
		switch r.URL.Path {
		case "/v1/databases/secret/connect":
			w.WriteHeader(403)
			_, _ = w.Write([]byte("{\"error\":\"you (dev@example.com) have no role on database secret in env dev: its account holder adds you with shipelle db users add secret dev@example.com --role reader|writer|schema_admin\"}"))
			return
		case "/v1/databases/ghost/connect":
			w.WriteHeader(404)
			_, _ = w.Write([]byte("{\"error\":\"database ghost not found in env dev: shipelle db create ghost first\"}"))
			return
		case "/v1/databases/notes/connect":
		default:
			w.WriteHeader(400)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		send := func(v map[string]string) {
			b, _ := json.Marshal(v)
			_ = c.Write(ctx, websocket.MessageText, b)
		}
		send(map[string]string{"type": "signin", "message": "To sign in, open https://microsoft.com/devicelogin and enter the code ABCD-EFGH"})
		if f.fail != "" {
			send(map[string]string{"type": "error", "message": f.fail})
			return
		}
		send(map[string]string{"type": "ready", "user": "dev@example.com", "database": "notes", "role": "reader"})
		nc := websocket.NetConn(ctx, c, websocket.MessageBinary)
		buf := make([]byte, 1024)
		for {
			n, err := nc.Read(buf)
			if err != nil {
				return
			}
			f.mu.Lock()
			f.got = append(f.got, buf[:n]...)
			f.mu.Unlock()
			if _, err := nc.Write(append([]byte("pg:"), buf[:n]...)); err != nil {
				return
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type psqlCall struct {
	args  []string
	env   []string
	reply string
}

func (f *fakeConnectServer) deps(call *psqlCall, code int) deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL}
	return deps{
		stdin:         strings.NewReader(""),
		http:          f.srv.Client(),
		getenv:        func(k string) string { return env[k] },
		stdinTerminal: func() bool { return false },
		serverTokens:  func() (auth.TokenSource, error) { return auth.Static("server-token"), nil },
		psql: func(ctx context.Context, args, env []string, _ io.Reader, stdout, _ io.Writer) (int, error) {
			call.args, call.env = args, env
			var host, port string
			for i := 0; i+1 < len(args); i++ {
				switch args[i] {
				case "-h":
					host = args[i+1]
				case "-p":
					port = args[i+1]
				}
			}
			conn, err := net.Dial("tcp", net.JoinHostPort(host, port))
			if err != nil {
				return 9, err
			}
			defer conn.Close()
			if _, err := conn.Write([]byte("select 1")); err != nil {
				return 9, err
			}
			b := make([]byte, len("pg:select 1"))
			if _, err := io.ReadFull(conn, b); err != nil {
				return 9, err
			}
			call.reply = string(b)
			_, _ = stdout.Write([]byte("psql ran\n"))
			return code, nil
		},
	}
}

func TestDBConnectRunsPsql(t *testing.T) {
	f := newFakeConnectServer(t)
	var call psqlCall
	code, out, errOut := runCmd(f.deps(&call, 3), "db", "connect", "notes", "--", "-c", "select 1")
	if code != 3 {
		t.Fatalf("exit %d, want psql's 3 (stderr %q)", code, errOut)
	}
	if out != "psql ran\n" {
		t.Fatalf("stdout %q", out)
	}
	if !strings.Contains(errOut, "sign in to Entra as yourself to open notes: To sign in, open https://microsoft.com/devicelogin and enter the code ABCD-EFGH") || !strings.Contains(errOut, "connected to database notes in env dev as dev@example.com (reader)") {
		t.Fatalf("stderr %q", errOut)
	}
	args := strings.Join(call.args, " ")
	if !strings.HasPrefix(args, "-h 127.0.0.1 -p ") || !strings.HasSuffix(args, " -U dev@example.com -d notes -c select 1") {
		t.Fatalf("psql args %q", args)
	}
	envs := strings.Join(call.env, " ")
	if envs != "PGSSLMODE=disable PGGSSENCMODE=disable" || strings.Contains(envs, "PGPASSWORD") {
		t.Fatalf("psql env %q", envs)
	}
	if call.reply != "pg:select 1" {
		t.Fatalf("relay reply %q", call.reply)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if string(f.got) != "select 1" || f.token != "Bearer server-token" || f.path != "/v1/databases/notes/connect" {
		t.Fatalf("server got %q token %q path %q", f.got, f.token, f.path)
	}
}

func TestDBConnectRefusals(t *testing.T) {
	f := newFakeConnectServer(t)
	var call psqlCall
	code, _, errOut := runCmd(f.deps(&call, 0), "db", "connect", "secret")
	if code != 1 || !strings.Contains(errOut, "have no role on database secret") || !strings.Contains(errOut, "shipelle db users add secret dev@example.com") || call.args != nil {
		t.Fatalf("no role: %d %q %v", code, errOut, call.args)
	}
	code, _, errOut = runCmd(f.deps(&call, 0), "db", "connect", "ghost")
	if code != 1 || !strings.Contains(errOut, "ghost") || call.args != nil {
		t.Fatalf("unknown db: %d %q", code, errOut)
	}
	f.fail = "the Entra sign-in did not complete: the Entra sign-in was declined"
	code, _, errOut = runCmd(f.deps(&call, 0), "db", "connect", "notes")
	if code != 1 || !strings.Contains(errOut, "the Entra sign-in was declined") || call.args != nil {
		t.Fatalf("declined: %d %q", code, errOut)
	}
}

func TestDBConnectUsage(t *testing.T) {
	f := newFakeConnectServer(t)
	var call psqlCall
	for _, args := range [][]string{{"db", "connect"}, {"db", "connect", "a", "b"}} {
		if code, _, errOut := runCmd(f.deps(&call, 0), args...); code != 2 || !strings.Contains(errOut, "shipelle db connect <db>") {
			t.Fatalf("%v: %d %q", args, code, errOut)
		}
	}
	if code, _, errOut := runCmd(f.deps(&call, 0), "db", "connect", "Bad-Name"); code != 2 || !strings.Contains(errOut, "database name") {
		t.Fatalf("bad name: %d %q", code, errOut)
	}
}

func TestDBConnectNeedsPsql(t *testing.T) {
	f := newFakeConnectServer(t)
	d := f.deps(&psqlCall{}, 0)
	d.psql = nil
	t.Setenv("PATH", t.TempDir())
	code, _, errOut := runCmd(d, "db", "connect", "notes")
	if code != 1 || !strings.Contains(errOut, "psql is not installed: install the PostgreSQL client") {
		t.Fatalf("no psql: %d %q", code, errOut)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.path != "" {
		t.Fatal("no session opens without psql")
	}
}

func TestPsqlEnvDropsPGVariables(t *testing.T) {
	t.Setenv("PGPASSWORD", "x")
	t.Setenv("PGHOST", "elsewhere")
	for _, kv := range psqlEnv() {
		if strings.HasPrefix(kv, "PG") {
			t.Fatalf("psql would inherit %s", kv)
		}
	}
}
