package pgadmin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/orbelle/shipelle/internal/pgtest"
)

const (
	pgImage       = "postgres:17"
	adminRole     = "devadmin"
	adminPassword = "admin-test-only"
)

var pgAddr string

func TestMain(m *testing.M) {
	os.Exit(runWithPostgres(m))
}

func runWithPostgres(m *testing.M) int {
	if !pgtest.DockerAvailable() {
		fmt.Fprintln(os.Stderr, "pgadmin: docker is not installed, so the Postgres tests are skipped")
		return m.Run()
	}
	pg, err := pgtest.Start(pgImage)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pgadmin: %v\n", err)
		return 1
	}
	pgAddr = pg.Addr
	if err := prepare(); err != nil {
		fmt.Fprintf(os.Stderr, "pgadmin: preparing Postgres: %v\n", err)
		return pg.Finish(1)
	}
	return pg.Finish(m.Run())
}

func connect(ctx context.Context, user, password, database string, params map[string]string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig("postgres://" + pgAddr + "/" + database + "?sslmode=disable")
	if err != nil {
		return nil, err
	}
	cfg.User, cfg.Password = user, password
	for k, v := range params {
		cfg.RuntimeParams[k] = v
	}
	return pgx.ConnectConfig(ctx, cfg)
}

func prepare() error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var c *pgx.Conn
	var err error
	for ctx.Err() == nil {
		if c, err = connect(ctx, "postgres", "super-test-only", "postgres", nil); err == nil {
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
	defer c.Close(ctx)
	for _, s := range []string{
		"CREATE ROLE " + adminRole + " LOGIN CREATEDB CREATEROLE PASSWORD '" + adminPassword + "'",
		"CREATE TABLE principals (name text PRIMARY KEY, oid text NOT NULL, kind text NOT NULL)",
		"GRANT SELECT ON principals TO " + adminRole,
		`CREATE FUNCTION pgaadauth_create_principal_with_oid(name text, oid text, kind text, isadmin boolean, mfa boolean) RETURNS text
		LANGUAGE plpgsql SECURITY DEFINER AS $f$
		BEGIN
			IF kind NOT IN ('user', 'service', 'group') THEN
				RAISE EXCEPTION 'unknown principal type %', kind;
			END IF;
			EXECUTE format('CREATE ROLE %I LOGIN PASSWORD %L', name, 'pw-' || oid);
			INSERT INTO principals VALUES (name, oid, kind);
			RETURN 'Created role for ' || name;
		END $f$`,
	} {
		if _, err := c.Exec(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}

func needPostgres(t *testing.T) (context.Context, Admin) {
	t.Helper()
	if pgAddr == "" {
		t.Skip("docker is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx, Admin{Connect: func(ctx context.Context, database string) (*pgx.Conn, error) {
		return connect(ctx, adminRole, adminPassword, database, nil)
	}}
}

func as(t *testing.T, ctx context.Context, p Principal, db string, params map[string]string) *pgx.Conn {
	t.Helper()
	c, err := connect(ctx, p.Name, password(p), db, params)
	if err != nil {
		t.Fatalf("%s connects to %s: %v", p.Name, db, err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

func app(name string) Principal {
	return Principal{Name: name, ObjectID: "oid-" + name, Type: Service}
}

func person(upn string) Principal {
	return Principal{Name: upn, ObjectID: "oid-" + upn, Type: Person}
}

func password(p Principal) string {
	return "pw-" + p.ObjectID
}

func sqlState(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func mustExec(t *testing.T, ctx context.Context, c *pgx.Conn, who, sql string) {
	t.Helper()
	if _, err := c.Exec(ctx, sql); err != nil {
		t.Fatalf("%s: %s: %v", who, sql, err)
	}
}

func mustRefuse(t *testing.T, ctx context.Context, c *pgx.Conn, who, sql string) {
	t.Helper()
	_, err := c.Exec(ctx, sql)
	if code := sqlState(err); code != "42501" {
		t.Fatalf("%s: %s: want permission denied (42501), got %v", who, sql, err)
	}
}

func TestCheckDatabase(t *testing.T) {
	for _, ok := range []string{"notes", "orders_v2", "a1"} {
		if err := CheckDatabase(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "p", "Notes", "1notes", "notes-db", "notes_", "no__tes", "postgres", "template1", "azure_sys", "azure", strings.Repeat("a", 41), "notes;drop"} {
		if CheckDatabase(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCheckRole(t *testing.T) {
	for _, r := range []string{"schema_admin", "writer", "reader"} {
		if CheckRole(r) != nil {
			t.Errorf("%s refused", r)
		}
	}
	for _, r := range []string{"", "admin", "owner", "Writer", "superuser"} {
		if CheckRole(r) == nil {
			t.Errorf("%q accepted", r)
		}
	}
}

func TestCreateIdempotent(t *testing.T) {
	ctx, a := needPostgres(t)
	created, err := a.Create(ctx, "orders")
	if err != nil || !created {
		t.Fatalf("first create: %v %v", created, err)
	}
	created, err = a.Create(ctx, "orders")
	if err != nil || created {
		t.Fatalf("second create: %v %v", created, err)
	}
	c, err := a.Connect(ctx, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	for _, name := range []string{"orders_schema_admin", "orders_writer", "orders_reader"} {
		var login bool
		if err := c.QueryRow(ctx, "SELECT rolcanlogin FROM pg_roles WHERE rolname = $1", name).Scan(&login); err != nil || login {
			t.Fatalf("group %s: login %v %v", name, login, err)
		}
	}
	var owner string
	if err := c.QueryRow(ctx, "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = 'orders'").Scan(&owner); err != nil || owner != adminRole {
		t.Fatalf("owner %q %v: the database stays the shipelle server's, never an app's", owner, err)
	}
	if m, err := a.Members(ctx, "orders"); err != nil || len(m) != 0 {
		t.Fatalf("members of a new database: %v %v", m, err)
	}
}

func TestRolesDoWhatFlyDocuments(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "shop"); err != nil {
		t.Fatal(err)
	}
	admin, writer, reader := app("shop-admin"), app("shop-writer"), app("shop-reader")
	for p, role := range map[Principal]string{admin: SchemaAdmin, writer: Writer, reader: Reader} {
		if err := a.Grant(ctx, "shop", p, role); err != nil {
			t.Fatalf("attach %s as %s: %v", p.Name, role, err)
		}
	}
	m, err := a.Members(ctx, "shop")
	if err != nil || fmt.Sprint(m) != "[{shop-admin schema_admin} {shop-reader reader} {shop-writer writer}]" {
		t.Fatalf("members: %v %v", m, err)
	}
	ac := as(t, ctx, admin, "shop", map[string]string{"options": "-c role=shop_schema_admin"})
	mustExec(t, ctx, ac, "schema_admin", "CREATE TABLE items (id serial PRIMARY KEY, n text)")
	mustExec(t, ctx, ac, "schema_admin", "CREATE SCHEMA extra")
	mustExec(t, ctx, ac, "schema_admin", "CREATE TABLE extra.notes (x int)")
	mustExec(t, ctx, ac, "schema_admin", "ALTER TABLE items ADD COLUMN at timestamptz")
	mustExec(t, ctx, ac, "schema_admin", "INSERT INTO items (n) VALUES ('from admin')")
	wc := as(t, ctx, writer, "shop", nil)
	mustExec(t, ctx, wc, "writer", "INSERT INTO items (n) VALUES ('w')")
	mustExec(t, ctx, wc, "writer", "UPDATE items SET n = 'w2' WHERE n = 'w'")
	mustExec(t, ctx, wc, "writer", "DELETE FROM items WHERE n = 'w2'")
	mustExec(t, ctx, wc, "writer", "INSERT INTO extra.notes VALUES (1)")
	mustRefuse(t, ctx, wc, "writer", "CREATE TABLE w (x int)")
	mustRefuse(t, ctx, wc, "writer", "CREATE SCHEMA w")
	mustRefuse(t, ctx, wc, "writer", "ALTER TABLE items ADD COLUMN y int")
	mustRefuse(t, ctx, wc, "writer", "DROP TABLE items")
	rc := as(t, ctx, reader, "shop", nil)
	var n int
	if err := rc.QueryRow(ctx, "SELECT count(*) FROM items").Scan(&n); err != nil || n != 1 {
		t.Fatalf("reader select: %d %v", n, err)
	}
	mustExec(t, ctx, rc, "reader", "SELECT * FROM extra.notes")
	mustRefuse(t, ctx, rc, "reader", "INSERT INTO items (n) VALUES ('r')")
	mustRefuse(t, ctx, rc, "reader", "UPDATE items SET n = 'r'")
	mustRefuse(t, ctx, rc, "reader", "DELETE FROM items")
	mustRefuse(t, ctx, rc, "reader", "CREATE TABLE r (x int)")
	for who, c := range map[string]*pgx.Conn{"schema_admin": ac, "writer": wc, "reader": rc} {
		mustRefuse(t, ctx, c, who, "CREATE ROLE intruder")
		mustRefuse(t, ctx, c, who, "CREATE DATABASE intruder")
	}
	if err := a.Grant(ctx, "shop", writer, Reader); err != nil {
		t.Fatal(err)
	}
	wc2 := as(t, ctx, writer, "shop", nil)
	mustRefuse(t, ctx, wc2, "writer made reader", "INSERT INTO items (n) VALUES ('again')")
	if m, _ := a.Members(ctx, "shop"); fmt.Sprint(m) != "[{shop-admin schema_admin} {shop-reader reader} {shop-writer reader}]" {
		t.Fatalf("members after set-role: %v", m)
	}
}

func TestAttachedAppCannotConnectToAnotherDatabase(t *testing.T) {
	ctx, a := needPostgres(t)
	for _, db := range []string{"iso_a", "iso_b"} {
		if _, err := a.Create(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	pa, pb := app("iso-a"), app("iso-b")
	if err := a.Grant(ctx, "iso_a", pa, Writer); err != nil {
		t.Fatal(err)
	}
	if err := a.Grant(ctx, "iso_b", pb, SchemaAdmin); err != nil {
		t.Fatal(err)
	}
	as(t, ctx, pa, "iso_a", nil)
	as(t, ctx, pb, "iso_b", nil)
	for _, c := range []struct {
		p  Principal
		db string
	}{{pa, "iso_b"}, {pb, "iso_a"}} {
		conn, err := connect(ctx, c.p.Name, password(c.p), c.db, nil)
		if err == nil {
			conn.Close(ctx)
			t.Fatalf("%s connected to %s", c.p.Name, c.db)
		}
		if sqlState(err) != "42501" || !strings.Contains(err.Error(), "permission denied for database") {
			t.Fatalf("%s to %s: %v", c.p.Name, c.db, err)
		}
	}
}

func TestDetachRevokes(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "gone"); err != nil {
		t.Fatal(err)
	}
	p := app("gone-app")
	if err := a.Grant(ctx, "gone", p, Writer); err != nil {
		t.Fatal(err)
	}
	as(t, ctx, p, "gone", nil)
	held, err := a.Revoke(ctx, "gone", p.Name)
	if err != nil || !held {
		t.Fatalf("detach: %v %v", held, err)
	}
	if c, err := connect(ctx, p.Name, password(p), "gone", nil); err == nil || sqlState(err) != "42501" {
		if c != nil {
			c.Close(ctx)
		}
		t.Fatalf("connect after detach: %v", err)
	}
	if m, err := a.Members(ctx, "gone"); err != nil || len(m) != 0 {
		t.Fatalf("members after detach: %v %v", m, err)
	}
	if held, err := a.Revoke(ctx, "gone", p.Name); err != nil || held {
		t.Fatalf("second detach: %v %v", held, err)
	}
	if held, err := a.Revoke(ctx, "gone", "never-attached"); err != nil || held {
		t.Fatalf("detach of an unknown principal: %v %v", held, err)
	}
}

func TestAttachNeedsTheDatabase(t *testing.T) {
	ctx, a := needPostgres(t)
	if err := a.Grant(ctx, "missing", app("lost"), Writer); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("attach to a missing database: %v", err)
	}
	if _, err := a.Revoke(ctx, "missing", "lost"); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("detach from a missing database: %v", err)
	}
	if err := a.Grant(ctx, "missing", app("lost"), "owner"); !errors.Is(err, ErrRole) {
		t.Fatalf("bad role: %v", err)
	}
	if _, err := a.Create(ctx, "Bad-Name"); !errors.Is(err, ErrDatabaseName) {
		t.Fatalf("bad name: %v", err)
	}
}

func TestUsersAddPersonAndApp(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "team"); err != nil {
		t.Fatal(err)
	}
	dev, svc := person("dev.one@example.com"), app("team-api")
	if err := a.Grant(ctx, "team", dev, SchemaAdmin); err != nil {
		t.Fatalf("person: %v", err)
	}
	if err := a.Grant(ctx, "team", svc, Reader); err != nil {
		t.Fatalf("app: %v", err)
	}
	if m, err := a.Members(ctx, "team"); err != nil || fmt.Sprint(m) != "[{dev.one@example.com schema_admin} {team-api reader}]" {
		t.Fatalf("members: %v %v", m, err)
	}
	as(t, ctx, dev, "team", nil)
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	for _, p := range []Principal{dev, svc} {
		var oid, kind string
		if err := c.QueryRow(ctx, "SELECT oid, kind FROM principals WHERE name = $1", p.Name).Scan(&oid, &kind); err != nil || oid != p.ObjectID || kind != p.Type {
			t.Fatalf("%s created as %q %q (%v), want %q %q", p.Name, oid, kind, err, p.ObjectID, p.Type)
		}
	}
	if err := a.Grant(ctx, "team", Principal{Name: "new-app", Type: Service}, Writer); err == nil {
		t.Fatal("an app with no role and no object id was granted")
	}
	if err := a.Grant(ctx, "team", Principal{Name: "new.person@example.com", Type: Person}, Writer); err == nil {
		t.Fatal("a person with no role and no object id was granted")
	}
	if err := a.Grant(ctx, "team", Principal{Name: "x", Type: "group"}, Writer); err == nil {
		t.Fatal("an unknown principal type was granted")
	}
}

func TestUsersSetRole(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "roles"); err != nil {
		t.Fatal(err)
	}
	dev := person("dev.two@example.com")
	if err := a.Grant(ctx, "roles", dev, Reader); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{Writer, Reader, SchemaAdmin, Writer} {
		if err := a.Grant(ctx, "roles", Principal{Name: dev.Name, Type: Person}, role); err != nil {
			t.Fatal(err)
		}
		if m, _ := a.Members(ctx, "roles"); len(m) != 1 || m[0].Role != role {
			t.Fatalf("after set-role %s: %v", role, m)
		}
	}
}

func TestUsersRemove(t *testing.T) {
	ctx, a := needPostgres(t)
	for _, db := range []string{"keep", "drop_from"} {
		if _, err := a.Create(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	dev := person("dev.three@example.com")
	for _, db := range []string{"keep", "drop_from"} {
		if err := a.Grant(ctx, db, dev, Writer); err != nil {
			t.Fatal(err)
		}
	}
	if held, err := a.Revoke(ctx, "drop_from", dev.Name); err != nil || !held {
		t.Fatalf("remove: %v %v", held, err)
	}
	if m, _ := a.Members(ctx, "drop_from"); len(m) != 0 {
		t.Fatalf("members after remove: %v", m)
	}
	if m, _ := a.Members(ctx, "keep"); len(m) != 1 {
		t.Fatalf("the other database lost its member: %v", m)
	}
	as(t, ctx, dev, "keep", nil)
	if c, err := connect(ctx, dev.Name, password(dev), "drop_from", nil); err == nil || sqlState(err) != "42501" {
		if c != nil {
			c.Close(ctx)
		}
		t.Fatalf("connect after remove: %v", err)
	}
}

func TestUsersRolesOnOwnDatabaseOnly(t *testing.T) {
	ctx, a := needPostgres(t)
	for _, db := range []string{"own", "theirs"} {
		if _, err := a.Create(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	admin, writer, reader := person("admin@example.com"), person("writer@example.com"), person("reader@example.com")
	for p, role := range map[Principal]string{admin: SchemaAdmin, writer: Writer, reader: Reader} {
		if err := a.Grant(ctx, "own", p, role); err != nil {
			t.Fatal(err)
		}
	}
	ac := as(t, ctx, admin, "own", map[string]string{"options": "-c role=own_schema_admin"})
	mustExec(t, ctx, ac, "schema_admin", "CREATE SCHEMA app")
	mustExec(t, ctx, ac, "schema_admin", "CREATE TABLE app.things (id bigserial PRIMARY KEY, v text)")
	mustExec(t, ctx, ac, "schema_admin", "CREATE INDEX things_v ON app.things (v)")
	wc := as(t, ctx, writer, "own", nil)
	mustExec(t, ctx, wc, "writer", "INSERT INTO app.things (v) VALUES ('a')")
	mustExec(t, ctx, wc, "writer", "UPDATE app.things SET v = 'b'")
	mustExec(t, ctx, wc, "writer", "DELETE FROM app.things")
	mustRefuse(t, ctx, wc, "writer", "CREATE TABLE app.more (x int)")
	mustRefuse(t, ctx, wc, "writer", "ALTER TABLE app.things ADD COLUMN y int")
	mustRefuse(t, ctx, wc, "writer", "DROP TABLE app.things")
	mustRefuse(t, ctx, wc, "writer", "TRUNCATE app.things")
	rc := as(t, ctx, reader, "own", nil)
	mustExec(t, ctx, rc, "reader", "SELECT * FROM app.things")
	mustRefuse(t, ctx, rc, "reader", "INSERT INTO app.things (v) VALUES ('r')")
	mustRefuse(t, ctx, rc, "reader", "CREATE TABLE r (x int)")
	for who, c := range map[string]*pgx.Conn{"schema_admin": ac, "writer": wc, "reader": rc} {
		mustRefuse(t, ctx, c, who, "CREATE ROLE intruder")
		mustRefuse(t, ctx, c, who, "CREATE DATABASE intruder")
	}
	for _, p := range []Principal{admin, writer, reader} {
		c, err := connect(ctx, p.Name, password(p), "theirs", nil)
		if err == nil {
			c.Close(ctx)
			t.Fatalf("%s connected to another database", p.Name)
		}
		if sqlState(err) != "42501" {
			t.Fatalf("%s to theirs: %v", p.Name, err)
		}
	}
}

func TestAnAppMadeAgainDoesNotGetItsRoleBack(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "again"); err != nil {
		t.Fatal(err)
	}
	old := app("again-app")
	if err := a.Grant(ctx, "again", old, Writer); err != nil {
		t.Fatal(err)
	}
	again := Principal{Name: old.Name, ObjectID: "oid-of-the-new-identity", Type: Service}
	refused := func(when string) {
		t.Helper()
		c, err := connect(ctx, again.Name, password(again), "again", nil)
		if err == nil {
			c.Close(ctx)
			t.Fatalf("%s: the app made again signs in with the old role", when)
		}
		if sqlState(err) != "28P01" {
			t.Fatalf("%s: %v", when, err)
		}
	}
	refused("before an attach")
	if m, err := a.Members(ctx, "again"); err != nil || fmt.Sprint(m) != "[{again-app writer}]" {
		t.Fatalf("the old role stays a member: %v %v", m, err)
	}
	if err := a.Grant(ctx, "again", again, Writer); err != nil {
		t.Fatal(err)
	}
	refused("after an attach")
	c, err := connect(ctx, "postgres", "super-test-only", "postgres", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	mustExec(t, ctx, c, "the administrator", `DROP ROLE "again-app"`)
	if _, err := c.Exec(ctx, "DELETE FROM principals WHERE name = 'again-app'"); err != nil {
		t.Fatal(err)
	}
	if m, err := a.Members(ctx, "again"); err != nil || len(m) != 0 {
		t.Fatalf("members after the role is dropped: %v %v", m, err)
	}
	if err := a.Grant(ctx, "again", again, Writer); err != nil {
		t.Fatal(err)
	}
	as(t, ctx, again, "again", nil)
}
