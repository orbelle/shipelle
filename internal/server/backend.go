package server

import (
	"context"
	"crypto/tls"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/orbelle/shipelle/internal/dashback"
	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/pgadmin"
)

type Backend struct {
	Collector *dashback.Collector
	Client    dashpb.DashboardClient
	Store     string
	close     []func()
}

func (b *Backend) Close() {
	for i := len(b.close) - 1; i >= 0; i-- {
		b.close[i]()
	}
}

func (s *Server) cacheStore(ctx context.Context, cfg Config) (dashback.Store, func(), error) {
	if cfg.CacheDSN != "" {
		pc, err := pgxpool.ParseConfig(cfg.CacheDSN)
		if err != nil {
			return nil, nil, err
		}
		pg, err := dashback.OpenPG(ctx, pc, "")
		if err != nil {
			return nil, nil, err
		}
		return pg, pg.Close, nil
	}
	host, user, role, err := s.CacheDatabase(ctx, cfg.CacheDatabase)
	if err != nil {
		return nil, nil, err
	}
	pc, err := pgxpool.ParseConfig("")
	if err != nil {
		return nil, nil, err
	}
	pc.ConnConfig.Host, pc.ConnConfig.Port, pc.ConnConfig.Database, pc.ConnConfig.User = host, pgadmin.Port, cfg.CacheDatabase, user
	pc.ConnConfig.TLSConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	pc.ConnConfig.Fallbacks = nil
	pc.MaxConns = 4
	pc.MaxConnLifetime = 30 * time.Minute
	tokens := s.Postgres.Tokens
	pc.BeforeConnect = func(ctx context.Context, cc *pgx.ConnConfig) error {
		tok, err := tokens.Token(ctx)
		if err != nil {
			return err
		}
		cc.Password = tok
		return nil
	}
	dashback.AsRole(pc, role)
	pg, err := dashback.OpenPG(ctx, pc, cfg.CacheDatabase)
	if err != nil {
		return nil, nil, err
	}
	return pg, pg.Close, nil
}

func (s *Server) StartBackend(ctx context.Context, cfg Config, store dashback.Store) (*Backend, error) {
	b := &Backend{}
	closeStore := func() {}
	var err error
	if store == nil {
		open, cancel := context.WithTimeout(ctx, 60*time.Second)
		store, closeStore, err = s.cacheStore(open, cfg)
		cancel()
	}
	if err != nil {
		s.Log.Warn("dashboard.cache", "store", "memory", "reason", err.Error())
		store, closeStore = &dashback.Memory{}, func() {}
	}
	b.close = append(b.close, closeStore)
	b.Store = store.Name()
	s.Log.Info("dashboard.cache", "store", b.Store)
	c := &dashback.Collector{Source: s.DashboardSource, Store: store, Log: s.Log, Every: cfg.CollectEvery, Gap: cfg.RefreshGap}
	c.DataSources = s.dashboardDataSources
	if s.Sandboxes != nil {
		c.Sandboxes = s.dashboardSandboxes
	}
	load, cancel := context.WithTimeout(ctx, 30*time.Second)
	if err := c.Load(load); err != nil {
		s.Log.Warn("dashboard.cache load", "error", err.Error())
	}
	cancel()
	lis, err := dashback.Listen(cfg.BackendAddr)
	if err != nil {
		b.Close()
		return nil, err
	}
	gs := dashback.NewGRPC(&dashback.Server{C: c, A: DashActions{S: s}, St: DashActions{S: s}})
	go func() { _ = gs.Serve(lis) }()
	b.close = append(b.close, gs.Stop)
	conn, err := grpc.NewClient("passthrough:///"+lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		b.Close()
		return nil, err
	}
	b.close = append(b.close, func() { _ = conn.Close() })
	b.Client = dashpb.NewDashboardClient(conn)
	b.Collector = c
	s.Kick = c.Kick
	c.Start(ctx)
	s.Log.Info("dashboard.backend", "addr", lis.Addr().String(), "every", c.Every.String(), "gap", c.Gap.String())
	return b, nil
}
