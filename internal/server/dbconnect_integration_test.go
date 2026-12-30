package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/client"
	"github.com/orbelle/shipelle/internal/pgtest"
)

var (
	containers   sync.Mutex
	connectPGMu  sync.Mutex
	connectPG    pgtest.Container
	connectUsers int
)

func connectPostgres(t *testing.T) string {
	t.Helper()
	if !pgtest.DockerAvailable() {
		t.Skip("docker is not installed, so the Postgres relay test is skipped")
	}
	connectPGMu.Lock()
	defer connectPGMu.Unlock()
	if connectUsers++; connectUsers == 1 {
		containers.Lock()
	}
	t.Cleanup(func() {
		connectPGMu.Lock()
		defer connectPGMu.Unlock()
		if connectUsers--; connectUsers > 0 {
			return
		}
		defer containers.Unlock()
		if connectPG.Finish(0) != 0 {
			t.Error("the Postgres container is left")
		}
		connectPG = pgtest.Container{}
	})
	if connectPG.ID == "" {
		c, err := pgtest.Start(pgtest.Image)
		if err != nil {
			t.Fatalf("Postgres container: %v", err)
		}
		if err := prepareConnectPostgres(c.Addr); err != nil {
			if c.Finish(0) != 0 {
				t.Error("the Postgres container is left")
			}
			t.Fatalf("Postgres container: %v", err)
		}
		connectPG = c
	}
	return connectPG.Addr
}

func pgSuper(ctx context.Context, addr, db string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig("postgres://" + addr + "/" + db + "?sslmode=disable")
	if err != nil {
		return nil, err
	}
	cfg.User, cfg.Password = "postgres", "super-test-only"
	return pgx.ConnectConfig(ctx, cfg)
}

func prepareConnectPostgres(addr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var c *pgx.Conn
	var err error
	for ctx.Err() == nil {
		if c, err = pgSuper(ctx, addr, "postgres"); err == nil {
			if err = c.Ping(ctx); err == nil {
				break
			}
			c.Close(ctx)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	for _, s := range []string{
		"CREATE DATABASE notes",
		"CREATE ROLE notes_reader NOLOGIN",
		"CREATE ROLE notes_schema_admin NOLOGIN",
		"CREATE ROLE \"dev@example.com\" LOGIN PASSWORD 'tok-dev' IN ROLE notes_reader",
		"CREATE ROLE \"lead@example.com\" LOGIN PASSWORD 'tok-lead' IN ROLE notes_schema_admin",
	} {
		if _, err := c.Exec(ctx, s); err != nil {
			c.Close(ctx)
			return err
		}
	}
	c.Close(ctx)
	p, err := pgSuper(ctx, addr, "notes")
	if err != nil {
		return err
	}
	defer p.Close(ctx)
	for _, s := range []string{
		"REVOKE ALL ON SCHEMA public FROM PUBLIC",
		"GRANT USAGE ON SCHEMA public TO notes_reader",
		"GRANT USAGE, CREATE ON SCHEMA public TO notes_schema_admin",
		"CREATE TABLE notes (x int)",
		"INSERT INTO notes VALUES (1)",
		"GRANT SELECT ON notes TO notes_reader",
	} {
		if _, err := p.Exec(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func containerDial(addr string) func(ctx context.Context, host, db, user, password string, params map[string]string) (*pgconn.HijackedConn, error) {
	return func(ctx context.Context, _, db, user, password string, params map[string]string) (*pgconn.HijackedConn, error) {
		cfg, err := pgconn.ParseConfig("postgres://" + addr + "/" + db + "?sslmode=disable")
		if err != nil {
			return nil, err
		}
		cfg.User, cfg.Password = user, password
		for k, v := range params {
			cfg.RuntimeParams[k] = v
		}
		var read io.Reader
		build := cfg.BuildFrontend
		cfg.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
			read = r
			return build(r, w)
		}
		conn, err := pgconn.ConnectConfig(ctx, cfg)
		if err != nil {
			return nil, err
		}
		h, err := conn.Hijack()
		if err != nil {
			return nil, err
		}
		h.Conn = wholeConn{h.Conn, read}
		return h, nil
	}
}

type wholeConn struct {
	net.Conn
	read io.Reader
}

func (c wholeConn) Read(b []byte) (int, error) { return c.read.Read(b) }

func relayedConn(t *testing.T, ce *connectEnv, email, entraToken string) (*pgx.Conn, *client.DBSession, error) {
	t.Helper()
	ce.entra.mu.Lock()
	ce.entra.token = entraToken
	ce.entra.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	c := client.Client{URL: ce.e.srv.URL, Version: "v1.0.0", Tokens: auth.Static(ce.e.is.sign("k1", claims(func(c jwt.MapClaims) { c["email"] = email }))), HTTP: ce.e.srv.Client()}
	var prompts []string
	sess, err := c.DBConnect(ctx, "notes", func(m string) { prompts = append(prompts, m) })
	if err != nil {
		return nil, nil, err
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "ABCD-EFGH") {
		t.Fatalf("sign-in prompt %q", prompts)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		local, err := ln.Accept()
		if err == nil {
			sess.Relay(ctx, local)
		}
	}()
	cfg, err := pgx.ParseConfig("postgres://" + ln.Addr().String() + "/notes?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.User = sess.User
	cfg.Password = ""
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect through the relay: %v", err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn, sess, nil
}

func pgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func TestDBConnectIntegrationReader(t *testing.T) {
	t.Parallel()
	addr := connectPostgres(t)
	ce := newContainerConnectAPI(t, addr)
	conn, sess, err := relayedConn(t, ce, "dev@example.com", "tok-dev")
	if err != nil {
		t.Fatal(err)
	}
	if sess.User != "dev@example.com" || sess.Database != "notes" || sess.Role != "reader" {
		t.Fatalf("session %+v", sess)
	}
	ctx := context.Background()
	var user, db string
	if err := conn.QueryRow(ctx, "select current_user, current_database()").Scan(&user, &db); err != nil || user != "dev@example.com" || db != "notes" {
		t.Fatalf("whoami %s %s %v", user, db, err)
	}
	var n int
	if err := conn.QueryRow(ctx, "select count(*) from notes").Scan(&n); err != nil || n != 1 {
		t.Fatalf("reader select %d %v", n, err)
	}
	if _, err := conn.Exec(ctx, "insert into notes values (2)"); pgCode(err) != "42501" {
		t.Fatalf("reader insert must be denied, got %v", err)
	}
	if _, err := conn.Exec(ctx, "create table dev_reader_check (x int)"); pgCode(err) != "42501" {
		t.Fatalf("reader create table must be denied, got %v", err)
	}
}

func TestDBConnectIntegrationSchemaAdmin(t *testing.T) {
	t.Parallel()
	addr := connectPostgres(t)
	ce := newContainerConnectAPI(t, addr)
	conn, _, err := relayedConn(t, ce, "lead@example.com", "tok-lead")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := conn.Exec(ctx, "create table dev_connect_check (x int)"); err != nil {
		t.Fatalf("schema_admin create table: %v", err)
	}
	var owner string
	if err := conn.QueryRow(ctx, "select tableowner from pg_tables where tablename = 'dev_connect_check'").Scan(&owner); err != nil || owner != "notes_schema_admin" {
		t.Fatalf("owner %q %v", owner, err)
	}
	if _, err := conn.Exec(ctx, "drop table dev_connect_check"); err != nil {
		t.Fatal(err)
	}
}

func TestDBConnectIntegrationWrongPerson(t *testing.T) {
	t.Parallel()
	addr := connectPostgres(t)
	ce := newContainerConnectAPI(t, addr)
	_, _, err := relayedConn(t, ce, "dev@example.com", "tok-lead")
	if err == nil || !strings.Contains(err.Error(), "Postgres refused dev@example.com on notes: FATAL: password authentication failed") {
		t.Fatalf("a token for someone else must be refused by Postgres: %v", err)
	}
}

func newContainerConnectAPI(t *testing.T, addr string) *connectEnv {
	ce := &connectEnv{entra: newFakeEntra(t, ""), logs: &lockedBuffer{}}
	ce.entra.interval = "0"
	e, _, fdb := newDBAPI(t, func(s *Server) {
		s.Log = slog.New(slog.NewJSONHandler(ce.logs, nil))
		s.DBConnect = DBConnect{SignIn: ce.entra.signIn(nil), Dial: containerDial(addr)}
	})
	ce.e, ce.fdb = e, fdb
	fdb.created["notes"] = true
	fdb.roles["notes"] = map[string]string{"dev@example.com": "reader", "lead@example.com": "schema_admin"}
	return ce
}
