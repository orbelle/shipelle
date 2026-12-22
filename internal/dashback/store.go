package dashback

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/orbelle/shipelle/internal/dashpb"
)

const keepCollections = 1000

type Memory struct {
	mu    sync.Mutex
	state State
	saved []Collection
}

func (m *Memory) Name() string { return "memory" }

func (m *Memory) Load(context.Context) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := State{Apps: map[string]Entry{}, CollectedAt: m.state.CollectedAt, Version: m.state.Version}
	for k, v := range m.state.Apps {
		out.Apps[k] = v
	}
	return out, nil
}

func (m *Memory) Save(_ context.Context, c Collection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saved = append(m.saved, c)
	if c.Err != "" {
		return nil
	}
	if m.state.Apps == nil {
		m.state.Apps = map[string]Entry{}
	}
	for _, e := range c.Changed {
		m.state.Apps[e.Detail.GetApp().GetName()] = e
	}
	for _, n := range c.Removed {
		delete(m.state.Apps, n)
	}
	m.state.CollectedAt, m.state.Version = c.Finished, c.Version
	return nil
}

func (m *Memory) Collections() []Collection {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Collection(nil), m.saved...)
}

type PG struct {
	Pool     *pgxpool.Pool
	Database string
}

var schema = []string{
	"CREATE TABLE IF NOT EXISTS app_state (name text PRIMARY KEY, detail jsonb NOT NULL, hash text NOT NULL, changed_at timestamptz NOT NULL)",
	"CREATE TABLE IF NOT EXISTS collections (id bigserial PRIMARY KEY, collect bigint NOT NULL, reason text NOT NULL, started_at timestamptz NOT NULL, finished_at timestamptz NOT NULL, apps integer NOT NULL, changed integer NOT NULL, removed integer NOT NULL, version bigint NOT NULL, error text NOT NULL DEFAULT '')",
}

func AsRole(cfg *pgxpool.Config, role string) {
	if role == "" {
		return
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE "+pgx.Identifier{role}.Sanitize())
		return err
	}
}

func OpenPG(ctx context.Context, cfg *pgxpool.Config, database string) (*PG, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	for _, s := range schema {
		if _, err := pool.Exec(ctx, s); err != nil {
			pool.Close()
			return nil, fmt.Errorf("cache schema: %w", err)
		}
	}
	return &PG{Pool: pool, Database: database}, nil
}

func (p *PG) Name() string { return "postgres" }

func (p *PG) Close() { p.Pool.Close() }

func (p *PG) Load(ctx context.Context) (State, error) {
	st := State{Apps: map[string]Entry{}}
	rows, err := p.Pool.Query(ctx, "SELECT name, detail::text, hash FROM app_state")
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var name, raw, hash string
		if err := rows.Scan(&name, &raw, &hash); err != nil {
			rows.Close()
			return st, err
		}
		d := &dashpb.AppDetail{}
		if err := protojson.Unmarshal([]byte(raw), d); err != nil {
			rows.Close()
			return st, fmt.Errorf("cache row %s: %w", name, err)
		}
		st.Apps[name] = Entry{Detail: d, Hash: hash}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	var finished time.Time
	var version int64
	err = p.Pool.QueryRow(ctx, "SELECT finished_at, version FROM collections WHERE error = '' ORDER BY id DESC LIMIT 1").Scan(&finished, &version)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return st, nil
	case err != nil:
		return st, err
	}
	st.CollectedAt, st.Version = finished, uint64(version)
	return st, nil
}

func (p *PG) Save(ctx context.Context, c Collection) error {
	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		if c.Err == "" {
			for _, e := range c.Changed {
				raw, err := protojson.Marshal(e.Detail)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "INSERT INTO app_state (name, detail, hash, changed_at) VALUES ($1, $2::jsonb, $3, $4) ON CONFLICT (name) DO UPDATE SET detail = EXCLUDED.detail, hash = EXCLUDED.hash, changed_at = EXCLUDED.changed_at", e.Detail.GetApp().GetName(), string(raw), e.Hash, c.Finished); err != nil {
					return err
				}
			}
			if len(c.Removed) > 0 {
				if _, err := tx.Exec(ctx, "DELETE FROM app_state WHERE name = ANY($1)", c.Removed); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, "INSERT INTO collections (collect, reason, started_at, finished_at, apps, changed, removed, version, error) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)", int64(c.ID), c.Reason, c.Started, c.Finished, c.Apps, len(c.Changed), len(c.Removed), int64(c.Version), c.Err); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM collections WHERE id <= (SELECT max(id) FROM collections) - $1", keepCollections)
		return err
	})
}
