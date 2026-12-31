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
		"SET allow_system_table_mods = on",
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
			EXECUTE format('GRANT %I TO %I WITH ADMIN OPTION', name, session_user);
			INSERT INTO principals AS had VALUES (name, oid, kind) ON CONFLICT ON CONSTRAINT principals_pkey DO UPDATE SET oid = excluded.oid, kind = excluded.kind;
			RETURN 'Created role for ' || name;
		END $f$`,
		`CREATE FUNCTION pg_catalog.pgaadauth_list_principals(isadminvalue boolean) RETURNS TABLE(rolename name, principaltype text, objectid text, tenantid text, ismfa integer, isadmin integer)
		LANGUAGE sql SECURITY DEFINER AS $f$
			SELECT r.rolname, p.kind, p.oid, 'tenant', 0, r.rolcreaterole::int FROM public.principals p JOIN pg_roles r ON r.rolname = p.name WHERE r.rolcreaterole OR NOT isadminvalue
		$f$`,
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

func again(old Principal) Principal {
	return Principal{Name: old.Name, ObjectID: "new-" + old.ObjectID, Type: Service}
}

func refusedSignIn(t *testing.T, ctx context.Context, p Principal, db, state string) {
	t.Helper()
	c, err := connect(ctx, p.Name, password(p), db, nil)
	if err == nil {
		c.Close(ctx)
		t.Fatalf("%s signs in to %s with the identity %s", p.Name, db, p.ObjectID)
	}
	if sqlState(err) != state {
		t.Fatalf("%s to %s: %v", p.Name, db, err)
	}
}

func superuser(t *testing.T, ctx context.Context, db string, stmts ...string) {
	t.Helper()
	c, err := connect(ctx, "postgres", "super-test-only", db, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	for _, s := range stmts {
		mustExec(t, ctx, c, "the administrator", s)
	}
}

func hasRole(t *testing.T, ctx context.Context, a Admin, role string) bool {
	t.Helper()
	c, err := a.Connect(ctx, Maintenance)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	ok, err := roleExists(ctx, c, role)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestAnAttachReplacesTheRoleOfTheOldApp(t *testing.T) {
	ctx, a := needPostgres(t)
	old := app("again-app")
	for _, db := range []string{"again", "again_other"} {
		if _, err := a.Create(ctx, db); err != nil {
			t.Fatal(err)
		}
		if err := a.Grant(ctx, db, old, SchemaAdmin); err != nil {
			t.Fatal(err)
		}
	}
	c := as(t, ctx, old, "again", map[string]string{"options": "-c role=again_schema_admin"})
	mustExec(t, ctx, c, "the old app", "CREATE TABLE kept AS SELECT 7 AS x")
	c.Close(ctx)
	made := again(old)
	refusedSignIn(t, ctx, made, "again", "28P01")
	if oid, err := a.Owner(ctx, old.Name); err != nil || oid != old.ObjectID {
		t.Fatalf("whose the role is: %q %v", oid, err)
	}
	if oid, err := a.Owner(ctx, "nobody-app"); err != nil || oid != "" {
		t.Fatalf("whose a role is that is not there: %q %v", oid, err)
	}
	if err := a.Grant(ctx, "again", made, Reader); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, as(t, ctx, made, "again", nil), "the new app", "SELECT x FROM kept")
	refusedSignIn(t, ctx, made, "again_other", "42501")
	refusedSignIn(t, ctx, old, "again", "28P01")
	if m, err := a.Members(ctx, "again"); err != nil || len(m) != 1 || m[0] != (Member{Name: made.Name, Role: Reader}) {
		t.Fatalf("members: %+v %v", m, err)
	}
	if m, err := a.Members(ctx, "again_other"); err != nil || len(m) != 0 {
		t.Fatalf("the new role has the old rights: %+v %v", m, err)
	}
}

func TestAnAttachKeepsTheTablesOfTheOldRole(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "owned"); err != nil {
		t.Fatal(err)
	}
	old := app("owner-app")
	if err := a.Grant(ctx, "owned", old, SchemaAdmin); err != nil {
		t.Fatal(err)
	}
	c := as(t, ctx, old, "owned", nil)
	mustExec(t, ctx, c, "the old app", "CREATE TABLE mine AS SELECT 7 AS x")
	c.Close(ctx)
	made := again(old)
	stays := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrRoleStays) {
			t.Fatalf("%s: %v", what, err)
		}
		for _, want := range []string{"in database owned", "removes no data", `REASSIGN OWNED BY "owner-app"`, `DROP ROLE "owner-app"`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s does not say %q: %v", what, want, err)
			}
		}
		superuser(t, ctx, "owned", "SELECT x FROM mine")
		if m, err := a.Members(ctx, "owned"); err != nil || len(m) != 0 {
			t.Fatalf("%s leaves the rights: %+v %v", what, m, err)
		}
	}
	dropped, err := a.Drop(ctx, old.Name, old.ObjectID)
	if dropped {
		t.Fatal("the owner of a table is dropped")
	}
	stays("destroy", err)
	stays("attach", a.Grant(ctx, "owned", made, Writer))
	superuser(t, ctx, "owned", `REASSIGN OWNED BY "owner-app" TO owned_schema_admin`)
	if err := a.Grant(ctx, "owned", made, SchemaAdmin); err != nil {
		t.Fatalf("after the operator's step: %v", err)
	}
	mustExec(t, ctx, as(t, ctx, made, "owned", map[string]string{"options": "-c role=owned_schema_admin"}), "the new app", "SELECT x FROM mine")
}

func TestDropTakesOnlyTheRoleOfTheIdentity(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "dropped"); err != nil {
		t.Fatal(err)
	}
	p := app("drop-app")
	if err := a.Grant(ctx, "dropped", p, Writer); err != nil {
		t.Fatal(err)
	}
	for _, oid := range []string{"", again(p).ObjectID} {
		if dropped, err := a.Drop(ctx, p.Name, oid); dropped || err != nil || !hasRole(t, ctx, a, p.Name) {
			t.Fatalf("with the identity %q: %v %v", oid, dropped, err)
		}
	}
	if dropped, err := a.Drop(ctx, p.Name, strings.ToUpper(p.ObjectID)); !dropped || err != nil || hasRole(t, ctx, a, p.Name) {
		t.Fatalf("drop: %v %v", dropped, err)
	}
	if dropped, err := a.Drop(ctx, p.Name, p.ObjectID); dropped || err != nil {
		t.Fatalf("drop again: %v %v", dropped, err)
	}
}

func TestAnAttachLeavesARoleThatShipelleDidNotMake(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "foreign_db"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ setup, want string }{
		"by-hand":    {`CREATE ROLE "by-hand" LOGIN`, "not the role of an app"},
		"an-admin":   {`SELECT pgaadauth_create_principal_with_oid('an-admin', 'oid-x', 'service', true, false); ALTER ROLE "an-admin" CREATEROLE`, "an administrator"},
		"has-others": {`SELECT pgaadauth_create_principal_with_oid('has-others', 'oid-y', 'service', false, false); GRANT pg_monitor TO "has-others"`, "a member of pg_monitor"},
	} {
		superuser(t, ctx, Maintenance, strings.Split(c.setup, "; ")...)
		err := a.Grant(ctx, "foreign_db", app(name), Writer)
		if !errors.Is(err, ErrRoleStays) || !strings.Contains(err.Error(), c.want) || !hasRole(t, ctx, a, name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if dropped, err := a.Drop(ctx, "an-admin", "oid-x"); dropped || !errors.Is(err, ErrRoleStays) || !hasRole(t, ctx, a, "an-admin") {
		t.Errorf("drop of an administrator: %v %v", dropped, err)
	}
}

func TestDeleteTakesTheDatabaseAndItsRoles(t *testing.T) {
	ctx, a := needPostgres(t)
	dev, other := person("delete.dev@example.com"), app("delete-app")
	for _, db := range []string{"deleted", "beside"} {
		if _, err := a.Create(ctx, db); err != nil {
			t.Fatal(err)
		}
		if err := a.Grant(ctx, db, dev, SchemaAdmin); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Grant(ctx, "deleted", other, Reader); err != nil {
		t.Fatal(err)
	}
	first := as(t, ctx, dev, "deleted", map[string]string{"options": "-c role=deleted_schema_admin"})
	mustExec(t, ctx, first, "schema_admin", "CREATE TABLE kept AS SELECT 7 AS x")
	as(t, ctx, dev, "deleted", nil)
	u, err := a.Use(ctx, "deleted")
	if want := "{[{delete-app reader} {delete.dev@example.com schema_admin}] [{delete.dev@example.com 2}]}"; err != nil || fmt.Sprint(u) != want {
		t.Fatalf("use: %v %v, want %s", u, err, want)
	}
	stop := errors.New("in use")
	if _, _, err := a.Delete(ctx, "deleted", func(Use) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("refused: %v", err)
	}
	mustExec(t, ctx, first, "schema_admin", "SELECT x FROM kept")
	got, left, err := a.Delete(ctx, "deleted", func(Use) error { return nil })
	if err != nil || left != "" || fmt.Sprint(got) != fmt.Sprint(u) {
		t.Fatalf("delete: %v %q %v", got, left, err)
	}
	if _, err := first.Exec(ctx, "SELECT 1"); err == nil {
		t.Error("an open connection goes on")
	}
	for role, stays := range map[string]bool{"deleted_schema_admin": false, "deleted_writer": false, "deleted_reader": false, dev.Name: true, other.Name: true, "beside_reader": true} {
		if hasRole(t, ctx, a, role) != stays {
			t.Errorf("role %s: want it there %v", role, stays)
		}
	}
	as(t, ctx, dev, "beside", nil)
	if _, err := a.Use(ctx, "deleted"); !errors.Is(err, ErrNoDatabase) {
		t.Errorf("use after delete: %v", err)
	}
	if made, err := a.Create(ctx, "deleted"); err != nil || !made {
		t.Fatalf("create again: %v %v", made, err)
	}
	refusedSignIn(t, ctx, dev, "deleted", "42501")
}

func TestDeleteLeavesADatabaseThatShipelleDidNotCreate(t *testing.T) {
	ctx, a := needPostgres(t)
	superuser(t, ctx, "postgres", "CREATE DATABASE by_hand", "CREATE DATABASE adopted", "CREATE DATABASE no_roles OWNER "+adminRole)
	for _, r := range Roles {
		superuser(t, ctx, "postgres", "CREATE ROLE "+Group("adopted", r))
	}
	for _, db := range []string{"by_hand", "adopted", "no_roles"} {
		_, useErr := a.Use(ctx, db)
		_, _, err := a.Delete(ctx, db, func(Use) error { return nil })
		if !errors.Is(useErr, ErrNotMade) || !errors.Is(err, ErrNotMade) {
			t.Errorf("%s: %v, %v", db, useErr, err)
		}
		superuser(t, ctx, db, "SELECT 1")
	}
	for _, db := range []string{"postgres", "template1", "azure_sys"} {
		if _, _, err := a.Delete(ctx, db, func(Use) error { return nil }); !errors.Is(err, ErrDatabaseName) {
			t.Errorf("%s: %v", db, err)
		}
	}
}

func TestDeleteSaysWhichRolesPostgresKeeps(t *testing.T) {
	ctx, a := needPostgres(t)
	if _, err := a.Create(ctx, "sticky"); err != nil {
		t.Fatal(err)
	}
	dev := person("sticky.dev@example.com")
	if err := a.Grant(ctx, "sticky", dev, Reader); err != nil {
		t.Fatal(err)
	}
	superuser(t, ctx, "postgres", "CREATE TABLE held (x int)", "GRANT SELECT ON held TO sticky_reader")
	_, left, err := a.Delete(ctx, "sticky", func(Use) error { return nil })
	if err != nil || !strings.Contains(left, "sticky_reader") || strings.Contains(left, "sticky_writer") {
		t.Fatalf("delete: %q %v", left, err)
	}
	if _, err := a.Create(ctx, "sticky"); err != nil {
		t.Fatal(err)
	}
	if m, err := a.Members(ctx, "sticky"); err != nil || len(m) != 0 {
		t.Errorf("the new database has the old users: %v %v", m, err)
	}
}
