package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/orbelle/shipelle/internal/azfake"
)

type fakePostgres struct {
	mu     sync.Mutex
	host   string
	db     string
	user   string
	pass   string
	params map[string]string
	got    []byte
	err    error
	dials  int
}

func (f *fakePostgres) dial(_ context.Context, host, db, user, password string, params map[string]string) (*pgconn.HijackedConn, error) {
	f.mu.Lock()
	f.dials++
	f.host, f.db, f.user, f.pass, f.params = host, db, user, password, params
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ours, theirs := net.Pipe()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := theirs.Read(buf)
			if err != nil {
				return
			}
			f.mu.Lock()
			f.got = append(f.got, buf[:n]...)
			f.mu.Unlock()
			if _, err := theirs.Write(append([]byte("echo:"), buf[:n]...)); err != nil {
				return
			}
		}
	}()
	return &pgconn.HijackedConn{Conn: ours, PID: 42, SecretKey: []byte{1, 2, 3, 4}, TxStatus: 'I', ParameterStatuses: map[string]string{"server_version": "17.6", "client_encoding": "UTF8"}}, nil
}

type connectEnv struct {
	e     *apiEnv
	fdb   *fakeDB
	az    *azfake.Server
	entra *fakeEntra
	pg    *fakePostgres
	logs  *lockedBuffer
}

func newConnectAPI(t *testing.T, configured bool) *connectEnv {
	ce := &connectEnv{entra: newFakeEntra(t, "person-entra-token"), pg: &fakePostgres{}, logs: &lockedBuffer{}}
	ce.entra.interval = "0"
	e, az, fdb := newDBAPI(t, func(s *Server) {
		s.Log = slog.New(slog.NewJSONHandler(ce.logs, nil))
		if configured {
			s.DBConnect = DBConnect{SignIn: ce.entra.signIn(nil), Dial: ce.pg.dial}
		}
	})
	ce.e, ce.fdb, ce.az = e, fdb, az
	fdb.created["notes"] = true
	fdb.roles["notes"] = map[string]string{"dev@example.com": "reader", "lead@example.com": "schema_admin"}
	return ce
}

func (ce *connectEnv) dial(t *testing.T, db string, mod func(jwt.MapClaims)) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	tok := ce.e.is.sign("k1", claims(mod))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(ce.e.srv.URL, "http")+"/v1/databases/"+db+"/connect", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}, ClientHeader: []string{"v1.0.0"}},
	})
}

func readControl(t *testing.T, c *websocket.Conn) dbControl {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	typ, b, err := c.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("control frame: %v %v %q", typ, err, b)
	}
	var m dbControl
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "person-entra-token") {
		t.Fatalf("the person's token reached the client: %s", b)
	}
	return m
}

func refusedWith(t *testing.T, resp *http.Response, err error, status int, want string) {
	t.Helper()
	if err == nil || resp == nil || resp.StatusCode != status {
		t.Fatalf("want %d, got %v %v", status, resp, err)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), want) {
		t.Fatalf("body %s, want %q", b, want)
	}
}

func TestDBConnectNotConfigured(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, false)
	_, resp, err := ce.dial(t, "notes", nil)
	refusedWith(t, resp, err, 503, "SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID")
}

func TestDBConnectRefusesWithoutRole(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, true)
	_, resp, err := ce.dial(t, "notes", func(c jwt.MapClaims) { c["email"] = "Other@example.com" })
	refusedWith(t, resp, err, 403, "you (other@example.com) have no role on database notes in env dev: its account holder adds you with shipelle db users add notes other@example.com")
	if ce.entra.startCount() != 0 || ce.pg.dials != 0 {
		t.Fatalf("a caller with no role must start no sign-in: starts %d dials %d", ce.entra.startCount(), ce.pg.dials)
	}
	_, resp, err = ce.dial(t, "ghost", nil)
	refusedWith(t, resp, err, 404, "database ghost not found in env dev")
	_, resp, err = ce.dial(t, "Bad-Name", nil)
	refusedWith(t, resp, err, 400, "database name")
	if ce.entra.startCount() != 0 {
		t.Fatal("no sign-in for a refused database")
	}
}

func TestDBConnectRelay(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, true)
	c, _, err := ce.dial(t, "notes", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if m := readControl(t, c); m.Type != "signin" || !strings.Contains(m.Message, "ABCD-EFGH") {
		t.Fatalf("signin frame %+v", m)
	}
	if m := readControl(t, c); m.Type != "ready" || m.User != "dev@example.com" || m.Database != "notes" || m.Role != "reader" {
		t.Fatalf("ready frame %+v", m)
	}
	ce.pg.mu.Lock()
	if ce.pg.host != pgHost || ce.pg.db != "notes" || ce.pg.user != "dev@example.com" || ce.pg.pass != "person-entra-token" || len(ce.pg.params) != 0 {
		t.Fatalf("dial %s %s %s %q %v", ce.pg.host, ce.pg.db, ce.pg.user, ce.pg.pass, ce.pg.params)
	}
	ce.pg.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nc := websocket.NetConn(ctx, c, websocket.MessageBinary)
	if _, err := nc.Write([]byte{0, 0, 0, 8, 4, 210, 22, 47}); err != nil {
		t.Fatal(err)
	}
	one := make([]byte, 1)
	if _, err := io.ReadFull(nc, one); err != nil || one[0] != 'N' {
		t.Fatalf("SSLRequest answer %q %v", one, err)
	}
	if _, err := nc.Write([]byte{0, 0, 0, 8, 4, 210, 22, 48}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(nc, one); err != nil || one[0] != 'N' {
		t.Fatalf("GSSENCRequest answer %q %v", one, err)
	}
	fe := pgproto3.NewFrontend(nc, nc)
	fe.Send(&pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: map[string]string{"user": "someone-else", "database": "other"}})
	if err := fe.Flush(); err != nil {
		t.Fatal(err)
	}
	var got []string
	for {
		msg, err := fe.Receive()
		if err != nil {
			t.Fatal(err)
		}
		switch m := msg.(type) {
		case *pgproto3.AuthenticationOk:
			got = append(got, "auth-ok")
		case *pgproto3.ParameterStatus:
			got = append(got, m.Name+"="+m.Value)
		case *pgproto3.BackendKeyData:
			got = append(got, "key")
			if m.ProcessID != 42 {
				t.Fatalf("pid %d", m.ProcessID)
			}
		case *pgproto3.ReadyForQuery:
			got = append(got, "ready:"+string(m.TxStatus))
		}
		if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
			break
		}
	}
	if strings.Join(got, ",") != "auth-ok,client_encoding=UTF8,server_version=17.6,key,ready:I" {
		t.Fatalf("startup answer %v", got)
	}
	if _, err := nc.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	back := make([]byte, len("echo:hello"))
	if _, err := io.ReadFull(nc, back); err != nil || string(back) != "echo:hello" {
		t.Fatalf("relay back %q %v", back, err)
	}
	ce.pg.mu.Lock()
	if string(ce.pg.got) != "hello" {
		t.Fatalf("postgres got %q: the startup must not reach it", ce.pg.got)
	}
	ce.pg.mu.Unlock()
	_ = nc.Close()
	waitLog(t, ce.logs, "db.connect.end")
	logs := ce.logs.String()
	if !strings.Contains(logs, "db.connect.start") || !strings.Contains(logs, `"database":"notes"`) || !strings.Contains(logs, `"role":"reader"`) || !strings.Contains(logs, `"caller":"dev@example.com"`) {
		t.Fatalf("audit %s", logs)
	}
	if strings.Contains(logs, "person-entra-token") {
		t.Fatal("the person's token reached the log")
	}
}

func waitLog(t *testing.T, l *lockedBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(l.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q in %s", want, l.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDBConnectSchemaAdminRole(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, true)
	c, _, err := ce.dial(t, "notes", func(c jwt.MapClaims) { c["email"] = "lead@example.com" })
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	readControl(t, c)
	if m := readControl(t, c); m.Type != "ready" || m.Role != "schema_admin" {
		t.Fatalf("ready %+v", m)
	}
	ce.pg.mu.Lock()
	defer ce.pg.mu.Unlock()
	if ce.pg.params["options"] != "-c role=notes_schema_admin" || ce.pg.user != "lead@example.com" {
		t.Fatalf("schema_admin params %v user %s", ce.pg.params, ce.pg.user)
	}
}

func TestDBConnectSignInFails(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, true)
	ce.entra.answers = []string{"authorization_declined"}
	c, _, err := ce.dial(t, "notes", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	readControl(t, c)
	if m := readControl(t, c); m.Type != "error" || !strings.Contains(m.Message, "the Entra sign-in did not complete: the Entra sign-in was declined") {
		t.Fatalf("error frame %+v", m)
	}
	if ce.pg.dials != 0 {
		t.Fatal("no Postgres dial without a token")
	}
}

func TestDBConnectPostgresRefuses(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, true)
	ce.pg.err = &pgconn.PgError{Severity: "FATAL", Code: "28000", Message: "password authentication failed for user dev@example.com"}
	c, _, err := ce.dial(t, "notes", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	readControl(t, c)
	m := readControl(t, c)
	if m.Type != "error" || !strings.Contains(m.Message, "Postgres refused dev@example.com on notes: FATAL: password authentication failed") || !strings.Contains(m.Message, "sign in to Entra as dev@example.com") {
		t.Fatalf("error frame %+v", m)
	}
	waitLog(t, ce.logs, "db.connect refused")
	if strings.Contains(ce.logs.String(), "person-entra-token") {
		t.Fatal("token in log")
	}
}

func TestDBConnectCancelRequestEnds(t *testing.T) {
	t.Parallel()
	ce := newConnectAPI(t, true)
	c, _, err := ce.dial(t, "notes", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	readControl(t, c)
	readControl(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nc := websocket.NetConn(ctx, c, websocket.MessageBinary)
	if _, err := nc.Write([]byte{0, 0, 0, 16, 4, 210, 22, 46, 0, 0, 0, 42, 1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := nc.Read(make([]byte, 1)); err == nil {
		t.Fatal("a CancelRequest must end the session")
	}
	waitLog(t, ce.logs, "cancel requests are not relayed")
	if strings.Contains(ce.logs.String(), "db.connect.start") {
		t.Fatal("no session starts on a cancel request")
	}
}

func TestPgMessage(t *testing.T) {
	t.Parallel()
	if got := pgMessage(errors.New("dial tcp: refused")); got != "dial tcp: refused" {
		t.Fatal(got)
	}
	if got := pgMessage(&pgconn.PgError{Severity: "FATAL", Message: "no"}); got != "FATAL: no" {
		t.Fatal(got)
	}
}
