package server

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/orbelle/shipelle/internal/azfake"
)

func cacheServer(t *testing.T) (*Server, *fakeDB, *lockedBuffer) {
	t.Helper()
	var s *Server
	_, az, fdb := newDBAPI(t, func(x *Server) { s = x })
	pg := az.ARM[pgServersPath]
	azfake.Dev(az)
	az.ARM[pgServersPath] = pg
	logs := &lockedBuffer{}
	s.Log = slog.New(slog.NewJSONHandler(logs, nil))
	return s, fdb, logs
}

func TestCacheDatabase(t *testing.T) {
	t.Parallel()
	s, fdb, _ := cacheServer(t)
	host, user, role, err := s.CacheDatabase(context.Background(), DefaultCacheDatabase)
	if err != nil {
		t.Fatal(err)
	}
	if host != pgHost || user != "dev-shipelle-agent" || role != "shipelle_dashboard_schema_admin" {
		t.Fatalf("cache database: host %q user %q role %q", host, user, role)
	}
	if !fdb.created["shipelle_dashboard"] || fdb.host != pgHost || fdb.user != "dev-shipelle-agent" {
		t.Fatalf("the admin did not create shipelle_dashboard on %s as the server: %v %s %s", pgHost, fdb.calls, fdb.host, fdb.user)
	}
	if _, _, _, err := s.CacheDatabase(context.Background(), DefaultCacheDatabase); err != nil || len(fdb.calls) != 1 {
		t.Fatalf("a second start created the database again, which re-grants on tables the admin does not own: %v %v", err, fdb.calls)
	}
	for _, bad := range []string{"Shipelle-Dashboard", "postgres", "x"} {
		if _, _, _, err := s.CacheDatabase(context.Background(), bad); err == nil {
			t.Errorf("database name %q accepted", bad)
		}
	}
	if len(fdb.calls) != 1 {
		t.Fatalf("a refused name reached Postgres: %v", fdb.calls)
	}
	fdb.err = errors.New("permission denied to create database")
	if _, _, _, err := s.CacheDatabase(context.Background(), "shipelle_dashboard_two"); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("a refused create: %v", err)
	}
}

func startFallback(t *testing.T, s *Server, cfg Config) *Backend {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cfg.BackendAddr = "127.0.0.1:0"
	b, err := s.StartBackend(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

func TestStartBackendFallsBackToMemory(t *testing.T) {
	t.Setenv("PGCONNECT_TIMEOUT", "2")
	t.Run("unreachable cache DSN", func(t *testing.T) {
		s, fdb, logs := cacheServer(t)
		start := time.Now()
		b := startFallback(t, s, Config{CacheDSN: "postgres://nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=2", CacheDatabase: DefaultCacheDatabase})
		if b.Store != "memory" || !strings.Contains(logs.String(), `"msg":"dashboard.cache","store":"memory","reason":`) {
			t.Fatalf("store %s, log %s", b.Store, logs.String())
		}
		if len(fdb.calls) != 0 {
			t.Fatalf("a DSN start asked the Entra admin: %v", fdb.calls)
		}
		if time.Since(start) > 20*time.Second {
			t.Fatalf("the fallback took %s", time.Since(start))
		}
	})
	t.Run("bad cache DSN", func(t *testing.T) {
		s, _, logs := cacheServer(t)
		if b := startFallback(t, s, Config{CacheDSN: "::not a dsn", CacheDatabase: DefaultCacheDatabase}); b.Store != "memory" || !strings.Contains(logs.String(), `"store":"memory"`) {
			t.Fatalf("store %s, log %s", b.Store, logs.String())
		}
	})
	t.Run("the Entra admin refuses the database", func(t *testing.T) {
		s, fdb, logs := cacheServer(t)
		fdb.err = errors.New("permission denied to create database")
		b := startFallback(t, s, Config{CacheDatabase: DefaultCacheDatabase})
		if b.Store != "memory" || !strings.Contains(logs.String(), "permission denied to create database") || fdb.calls[0] != "create shipelle_dashboard" {
			t.Fatalf("store %s, calls %v, log %s", b.Store, fdb.calls, logs.String())
		}
	})
	t.Run("the cache database is made but cannot be reached", func(t *testing.T) {
		s, fdb, logs := cacheServer(t)
		b := startFallback(t, s, Config{CacheDatabase: DefaultCacheDatabase})
		if b.Store != "memory" || !fdb.created["shipelle_dashboard"] || !strings.Contains(logs.String(), `"store":"memory"`) {
			t.Fatalf("store %s, calls %v, log %s", b.Store, fdb.calls, logs.String())
		}
	})
	t.Run("the memory store still serves and collects", func(t *testing.T) {
		s, _, _ := cacheServer(t)
		b := startFallback(t, s, Config{CacheDSN: "::not a dsn", CacheDatabase: DefaultCacheDatabase})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		id, _ := b.Collector.Refresh("test")
		b.Collector.Wait(ctx, id)
		if ctx.Err() != nil || len(b.Collector.Snapshot().GetApps()) == 0 {
			t.Fatalf("the memory-backed collector has no apps: %v", b.Collector.Snapshot())
		}
	})
}
