package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/auth"
)

type fakeDBServer struct {
	mu     sync.Mutex
	calls  []string
	bodies []map[string]string
	status int
	answer string
	srv    *httptest.Server
}

func newFakeDBServer(t *testing.T) *fakeDBServer {
	f := &fakeDBServer{status: 200}
	f.srv = newNamedHealthServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]string
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.bodies = append(f.bodies, body)
		status, answer := f.status, f.answer
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDBServer) deps() deps {
	env := map[string]string{"SHIPELLE_SERVER_URL": f.srv.URL}
	return deps{
		http:         f.srv.Client(),
		getenv:       func(k string) string { return env[k] },
		serverTokens: func() (auth.TokenSource, error) { return auth.Static("server-token"), nil },
		now:          func() time.Time { return time.Date(2026, 12, 2, 7, 30, 0, 0, time.UTC) },
	}
}

func TestDBCreate(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","server":"dev-psql","created":true}`
	code, out, errOut := runRead(f.deps(), "db", "create", "notes")
	if code != 0 || !strings.Contains(out, "created database notes on dev-psql in env dev") || !strings.Contains(out, "shipelle db attach notes -a <app>") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if len(f.calls) != 1 || f.calls[0] != "POST /v1/databases/notes" {
		t.Fatalf("calls %v", f.calls)
	}
	f.answer = `{"env":"dev","database":"notes","server":"dev-psql","created":false}`
	if code, out, _ := runRead(f.deps(), "db", "create", "notes"); code != 0 || !strings.Contains(out, "database notes already exists") {
		t.Fatalf("again: %d %q", code, out)
	}
	if code, out, _ := runRead(f.deps(), "db", "create", "notes", "--json"); code != 0 || !strings.Contains(out, `"created": false`) {
		t.Fatalf("json: %d %q", code, out)
	}
}

func TestDBCreateRefused(t *testing.T) {
	f := newFakeDBServer(t)
	f.status, f.answer = 409, `{"error":"the shipelle server's identity is not an Entra admin of Postgres server dev-psql"}`
	if code, _, errOut := runRead(f.deps(), "db", "create", "notes"); code != 1 || !strings.Contains(errOut, "not an Entra admin") {
		t.Fatalf("refused: %d %q", code, errOut)
	}
	f.status, f.answer = 404, "404 page not found"
	if code, _, errOut := runRead(f.deps(), "db", "create", "notes"); code != 1 || !strings.Contains(errOut, "needs a newer shipelle server release") {
		t.Fatalf("old server: %d %q", code, errOut)
	}
}

func TestDBAttach(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","app":"notes","role":"writer","user":"notes","vars":["PGHOST","PGPORT","PGDATABASE","PGUSER","PGSSLMODE","DATABASE_URL"],"revision":"notes--dabc","state":"done"}`
	code, out, errOut := runRead(f.deps(), "db", "attach", "notes", "-a", "notes")
	if code != 0 || !strings.Contains(out, "attached database notes to app notes in env dev as writer") || !strings.Contains(out, "no password") || !strings.Contains(out, "PGHOST, PGPORT, PGDATABASE, PGUSER, PGSSLMODE, DATABASE_URL") || !strings.Contains(out, "notes--dabc") {
		t.Fatalf("attach: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "POST /v1/databases/notes/attach" || f.bodies[0]["app"] != "notes" || f.bodies[0]["role"] != "writer" {
		t.Fatalf("request %v %v", f.calls, f.bodies)
	}
	if code, _, _ := runRead(f.deps(), "db", "attach", "notes", "--app", "notes", "--role", "schema_admin"); code != 0 || f.bodies[1]["role"] != "schema_admin" {
		t.Fatalf("role: %d %v", code, f.bodies)
	}
	f.status, f.answer = 404, `{"error":"database notes not found in env dev: shipelle db create notes first"}`
	if code, _, errOut := runRead(f.deps(), "db", "attach", "notes", "-a", "notes"); code != 1 || !strings.Contains(errOut, "shipelle db create notes first") {
		t.Fatalf("missing database: %d %q", code, errOut)
	}
}

func TestDBDetach(t *testing.T) {
	f := newFakeDBServer(t)
	f.answer = `{"env":"dev","database":"notes","app":"notes","revoked":true,"revision":"notes--dxyz","state":"done"}`
	code, out, errOut := runRead(f.deps(), "db", "detach", "notes", "-a", "notes")
	if code != 0 || !strings.Contains(out, "detached database notes from app notes in env dev") || !strings.Contains(out, "notes--dxyz") {
		t.Fatalf("detach: %d %q %q", code, out, errOut)
	}
	if f.calls[0] != "POST /v1/databases/notes/detach" || f.bodies[0]["app"] != "notes" || f.bodies[0]["role"] != "" {
		t.Fatalf("request %v %v", f.calls, f.bodies)
	}
	if code, _, errOut := runRead(f.deps(), "db", "detach", "notes", "-a", "notes", "--role", "writer"); code != 2 {
		t.Fatalf("detach takes no role: %d %q", code, errOut)
	}
}
