package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/pgadmin"
)

const deleteTimeout = 2 * time.Minute

type dbDeletion struct {
	Env         string               `json:"env"`
	Database    string               `json:"database"`
	Server      string               `json:"server"`
	Deleted     bool                 `json:"deleted"`
	Users       []dbUser             `json:"users"`
	Connections []pgadmin.Connection `json:"connections"`
	RolesLeft   string               `json:"rolesLeft,omitempty"`
}

func (s *Server) unusedDatabase(ctx context.Context, server, db string) (func(pgadmin.Use) error, error) {
	attached := map[string]bool{}
	err := s.listApps(ctx, func(a publishedApp) {
		attached[a.Name] = attachedTo(a.Tags, server, db) || a.Tags[databaseTag] == db && a.Tags[databaseHostTag] == ""
	})
	if err != nil {
		return nil, err
	}
	jobs, err := s.listJobs(ctx)
	if err != nil {
		return nil, err
	}
	return func(u pgadmin.Use) error {
		var users []string
		for name, on := range attached {
			switch {
			case on:
				users = append(users, "app "+name+" is attached to it (shipelle db detach "+db+" -a "+name+")")
			case memberRole(u.Members, name) != "":
				users = append(users, "app "+name+" has a role on it (shipelle db users remove "+db+" "+name+")")
			}
		}
		for _, j := range jobs {
			if app := j.Tags[appTag]; j.isOf(app) && j.user() != "" && memberRole(u.Members, j.user()) != "" {
				users = append(users, "schedule "+j.Tags[scheduleTag]+" of app "+app+" has a role on it")
			}
		}
		if len(users) == 0 {
			return nil
		}
		slices.Sort(users)
		return &pgUnavailable{"database " + db + " is in use, so it is not deleted: " + strings.Join(users, "; ")}
	}, nil
}

func (s *Server) deletable(ctx context.Context, db string) (pgServer, DBAdmin, func(pgadmin.Use) error, error) {
	if err := pgadmin.CheckDatabase(db); err != nil {
		return pgServer{}, nil, nil, err
	}
	if slices.Contains(s.Postgres.Caches, db) {
		return pgServer{}, nil, nil, &pgUnavailable{"database " + db + " is the cache of the dashboard, so it is not deleted"}
	}
	srv, admin, err := s.postgres(ctx)
	if err != nil {
		return pgServer{}, nil, nil, err
	}
	allow, err := s.unusedDatabase(ctx, srv.name, db)
	return srv, admin, allow, err
}

func (s *Server) deletion(server, db string, u pgadmin.Use) dbDeletion {
	out := dbDeletion{Env: s.Env, Database: db, Server: server, Users: []dbUser{}, Connections: append([]pgadmin.Connection{}, u.Connections...)}
	for _, m := range u.Members {
		out.Users = append(out.Users, dbUser{Name: m.Name, Role: m.Role, Kind: kindOf(m.Name)})
	}
	return out
}

func (s *Server) deleteFail(w http.ResponseWriter, db string, caller Caller, err error) {
	if errors.Is(err, pgadmin.ErrNoDatabase) {
		fail(w, http.StatusNotFound, "no database "+db+" in env "+s.Env)
		return
	}
	s.pgFail(w, "db.delete", db, "", caller, err)
}

func (s *Server) databaseDeletion(w http.ResponseWriter, r *http.Request, caller Caller) {
	db := r.PathValue("db")
	srv, admin, allow, err := s.deletable(r.Context(), db)
	var u pgadmin.Use
	if err == nil {
		u, err = admin.Use(r.Context(), db)
	}
	if err == nil {
		err = allow(u)
	}
	if err != nil {
		s.deleteFail(w, db, caller, err)
		return
	}
	writeJSON(w, http.StatusOK, s.deletion(srv.name, db, u))
}

func (s *Server) deleteDatabase(w http.ResponseWriter, r *http.Request, caller Caller) {
	db := r.PathValue("db")
	var body struct {
		Confirm string `json:"confirm"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Confirm != db {
		fail(w, http.StatusBadRequest, "delete needs the database's name as \"confirm\" in the body")
		return
	}
	srv, admin, allow, err := s.deletable(r.Context(), db)
	if err != nil {
		s.deleteFail(w, db, caller, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), deleteTimeout)
	defer cancel()
	u, left, err := admin.Delete(ctx, db, allow)
	if err != nil {
		s.deleteFail(w, db, caller, err)
		return
	}
	res := s.deletion(srv.name, db, u)
	res.Deleted, res.RolesLeft = true, left
	s.audit("db.delete", caller, "", "database", db, "server", srv.name, "users", res.Users, "connections", res.Connections, "rolesLeft", left)
	writeJSON(w, http.StatusOK, res)
}
