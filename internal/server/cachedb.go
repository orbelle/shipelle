package server

import (
	"context"
	"errors"

	"github.com/orbelle/shipelle/internal/pgadmin"
)

const DefaultCacheDatabase = "shipelle_dashboard"

func (s *Server) CacheDatabase(ctx context.Context, db string) (host, user, role string, err error) {
	if err := pgadmin.CheckDatabase(db); err != nil {
		return "", "", "", err
	}
	srv, admin, err := s.postgres(ctx)
	if err != nil {
		return "", "", "", err
	}
	_, err = admin.Members(ctx, db)
	if errors.Is(err, pgadmin.ErrNoDatabase) {
		_, err = admin.Create(ctx, db)
	}
	if err != nil {
		return "", "", "", err
	}
	return srv.host, srv.admin, pgadmin.Group(db, pgadmin.SchemaAdmin), nil
}
