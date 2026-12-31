package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/databases"
	"github.com/orbelle/shipelle/internal/pgadmin"
)

const restoreLag = 5 * time.Minute

type dbBackup struct {
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Completed time.Time `json:"completed"`
}

type dbBackups struct {
	Env      string     `json:"env"`
	Database string     `json:"database"`
	Server   string     `json:"server"`
	Earliest time.Time  `json:"earliest,omitzero"`
	Latest   time.Time  `json:"latest,omitzero"`
	Backups  []dbBackup `json:"backups"`
}

func (s *Server) listDatabaseBackups(w http.ResponseWriter, r *http.Request, caller Caller) {
	const action = "db.backup.list"
	db := r.PathValue("db")
	if err := pgadmin.CheckDatabase(db); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	srv, err := s.findPostgres(r.Context())
	if err == nil {
		err = s.databaseWithinLimit(r.Context(), caller, srv.name, db)
	}
	if err != nil {
		s.pgFail(w, action, db, "", caller, err)
		return
	}
	found := false
	err = s.ARM.List(r.Context(), pgServers+"/"+srv.name+"/databases", databases.APIVersion, func(raw json.RawMessage) error {
		var v struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		found = found || v.Name == db
		return nil
	})
	if err == nil && !found {
		err = pgadmin.ErrNoDatabase
	}
	if err != nil {
		s.pgFail(w, action, db, "", caller, err)
		return
	}
	out := dbBackups{Env: s.Env, Database: db, Server: srv.name, Backups: []dbBackup{}}
	latest := time.Now().UTC().Add(-restoreLag).Truncate(time.Second)
	if !srv.earliestRestore.IsZero() && !latest.Before(srv.earliestRestore) {
		out.Earliest, out.Latest = srv.earliestRestore.UTC(), latest
		err = s.ARM.List(r.Context(), pgServers+"/"+srv.name+"/backups", databases.APIVersion, func(raw json.RawMessage) error {
			var v struct {
				Name       string `json:"name"`
				Properties struct {
					Type      string   `json:"backupType"`
					Completed arm.Time `json:"completedTime"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			done := v.Properties.Completed.UTC()
			if !done.Before(out.Earliest) && !done.After(out.Latest) {
				out.Backups = append(out.Backups, dbBackup{Name: v.Name, Type: v.Properties.Type, Completed: done})
			}
			return nil
		})
		if err != nil {
			s.pgFail(w, action, db, "", caller, err)
			return
		}
	}
	sort.Slice(out.Backups, func(i, j int) bool { return out.Backups[i].Completed.After(out.Backups[j].Completed) })
	s.Log.Info(action, "caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "server", srv.name, "backups", len(out.Backups))
	writeJSON(w, http.StatusOK, out)
}
