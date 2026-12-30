package dashback

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/pgadmin"
	"github.com/orbelle/shipelle/internal/pgtest"
)

const pgImage = "postgres:17"

var pgAddr string

func TestMain(m *testing.M) {
	os.Exit(runWithPostgres(m))
}

func runWithPostgres(m *testing.M) int {
	if !pgtest.DockerAvailable() {
		fmt.Fprintln(os.Stderr, "dashback: docker is not installed, so the Postgres tests are skipped")
		return m.Run()
	}
	pg, err := pgtest.Start(pgImage)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dashback: %v\n", err)
		return 1
	}
	pgAddr = pg.Addr
	if err := preparePG(); err != nil {
		fmt.Fprintf(os.Stderr, "dashback: preparing Postgres: %v\n", err)
		return pg.Finish(1)
	}
	return pg.Finish(m.Run())
}

func superConn(ctx context.Context, db string) (*pgx.Conn, error) {
	return pgx.Connect(ctx, "postgres://postgres:super-test-only@"+pgAddr+"/"+db+"?sslmode=disable")
}

func preparePG() error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var c *pgx.Conn
	var err error
	for ctx.Err() == nil {
		if c, err = superConn(ctx, "postgres"); err == nil {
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
		"CREATE ROLE devadmin LOGIN CREATEDB CREATEROLE PASSWORD 'admin-test-only'",
		"CREATE DATABASE shipelle_dashboard",
		"CREATE ROLE shipelle_dashboard_schema_admin NOLOGIN",
		"GRANT shipelle_dashboard_schema_admin TO devadmin WITH INHERIT FALSE, SET TRUE",
		"GRANT CONNECT ON DATABASE shipelle_dashboard TO shipelle_dashboard_schema_admin",
	} {
		if _, err := c.Exec(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	d, err := superConn(ctx, "shipelle_dashboard")
	if err != nil {
		return err
	}
	defer d.Close(ctx)
	for _, s := range []string{
		"REVOKE ALL ON SCHEMA public FROM PUBLIC",
		"GRANT USAGE, CREATE ON SCHEMA public TO shipelle_dashboard_schema_admin",
	} {
		if _, err := d.Exec(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}

func openPG(t *testing.T) *PG {
	t.Helper()
	if pgAddr == "" {
		t.Skip("docker is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig("postgres://devadmin:admin-test-only@" + pgAddr + "/shipelle_dashboard?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	AsRole(cfg, "shipelle_dashboard_schema_admin")
	p, err := OpenPG(ctx, cfg, "shipelle_dashboard")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if _, err := p.Pool.Exec(ctx, "TRUNCATE app_state, collections"); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPGStoreRoundTrip(t *testing.T) {
	p := openPG(t)
	src := newSource("web", "api")
	c := newCollector(t, src, p)
	c.Refresh("x")
	waitIdle(t, c)
	src.set("web", "unhealthy")
	src.set("api", "")
	time.Sleep(250 * time.Millisecond)
	c.Refresh("y")
	waitIdle(t, c)
	st, err := p.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Apps) != 1 || st.Apps["web"].Detail.GetApp().GetHealth() != "unhealthy" || st.Version != 2 || st.CollectedAt.IsZero() {
		t.Fatalf("stored state: %+v", st)
	}
	var n int
	if err := p.Pool.QueryRow(context.Background(), "SELECT count(*) FROM collections").Scan(&n); err != nil || n != 2 {
		t.Fatalf("collections: %d %v", n, err)
	}
}

func TestPGStoreServesLastCollectionAtStart(t *testing.T) {
	p := openPG(t)
	c := newCollector(t, newSource("web", "api", "db"), p)
	c.Refresh("x")
	waitIdle(t, c)
	blocked := newSource()
	blocked.gate = make(chan struct{})
	again := &Collector{Source: blocked.collect, Store: p}
	if err := again.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := again.Snapshot()
	if len(snap.Apps) != 3 || snap.CollectedUnixMs == 0 {
		t.Fatalf("a restarted backend does not serve the stored collection: %+v", snap)
	}
	d, ok := again.Detail("api")
	if !ok || d.GetApp().GetName() != "api" {
		t.Fatalf("detail from the store: %+v", d)
	}
}

func TestPGStoreSchemaAdminOnly(t *testing.T) {
	p := openPG(t)
	var owner string
	if err := p.Pool.QueryRow(context.Background(), "SELECT tableowner FROM pg_tables WHERE tablename = 'app_state'").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != "shipelle_dashboard_schema_admin" {
		t.Fatalf("app_state is owned by %s, want shipelle_dashboard_schema_admin", owner)
	}
}

func TestPGStoreKeepsFailedCollections(t *testing.T) {
	p := openPG(t)
	err := p.Save(context.Background(), Collection{ID: 7, Reason: "timer", Started: time.Now(), Finished: time.Now(), Err: "ARM refused"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := p.Load(context.Background())
	if err != nil || len(st.Apps) != 0 || !st.CollectedAt.IsZero() {
		t.Fatalf("a failed collection counted as collected: %+v %v", st, err)
	}
}

func TestPGStoreCreatesDatabase(t *testing.T) {
	if pgAddr == "" {
		t.Skip("docker is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	admin := pgadmin.Admin{Connect: func(ctx context.Context, database string) (*pgx.Conn, error) {
		return pgx.Connect(ctx, "postgres://devadmin:admin-test-only@"+pgAddr+"/"+database+"?sslmode=disable")
	}}
	const db = "shipelle_dash_made"
	made, err := admin.Create(ctx, db)
	if err != nil || !made {
		t.Fatalf("create %s: %v %v", db, made, err)
	}
	cfg, err := pgxpool.ParseConfig("postgres://devadmin:admin-test-only@" + pgAddr + "/" + db + "?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	role := pgadmin.Group(db, pgadmin.SchemaAdmin)
	AsRole(cfg, role)
	p, err := OpenPG(ctx, cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	d := &dashpb.AppDetail{App: &dashpb.App{Name: "web", Health: "Healthy"}}
	if err := p.Save(ctx, Collection{ID: 1, Reason: "start", Started: time.Now(), Finished: time.Now(), Apps: 1, Changed: []Entry{{Detail: d, Hash: hashOf(d)}}, Version: 1}); err != nil {
		t.Fatal(err)
	}
	st, err := p.Load(ctx)
	if err != nil || st.Version != 1 || st.Apps["web"].Detail.GetApp().GetHealth() != "Healthy" {
		t.Fatalf("load from the made database: %+v %v", st, err)
	}
	var owner string
	if err := p.Pool.QueryRow(ctx, "SELECT tableowner FROM pg_tables WHERE tablename = 'app_state'").Scan(&owner); err != nil || owner != role {
		t.Fatalf("app_state is owned by %q, want %s: %v", owner, role, err)
	}
	if _, err := admin.Members(ctx, db); err != nil {
		t.Fatalf("a second start does not find the made database, so it would create it again: %v", err)
	}
	p2, err := OpenPG(ctx, cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	if st, err := p2.Load(ctx); err != nil || st.Apps["web"].Detail == nil {
		t.Fatalf("a restart lost the cache: %+v %v", st, err)
	}
}
