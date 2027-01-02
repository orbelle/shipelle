package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/databases"
	"github.com/orbelle/shipelle/internal/pgadmin"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	PostgresScope   = "https://ossrdbms-aad.database.windows.net/.default"
	databaseTag     = "Database"
	databaseRoleTag = "DatabaseRole"
	databaseHostTag = "DatabaseHost"
	pgServers       = "/providers/Microsoft.DBforPostgreSQL/flexibleServers"
)

var databaseVarNames = []string{"PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "PGSSLMODE", "PGOPTIONS", "DATABASE_URL"}

type DBAdmin interface {
	Create(ctx context.Context, db string) (bool, error)
	Grant(ctx context.Context, db string, p pgadmin.Principal, role string) error
	Revoke(ctx context.Context, db, principal string) (bool, error)
	Members(ctx context.Context, db string) ([]pgadmin.Member, error)
	Owner(ctx context.Context, role string) (string, error)
	Drop(ctx context.Context, role, objectID string) (bool, error)
	Use(ctx context.Context, db string) (pgadmin.Use, error)
	Delete(ctx context.Context, db string, allow func(pgadmin.Use) error) (pgadmin.Use, string, error)
}

type Postgres struct {
	Server       string
	Admin        string
	PeopleDomain string
	Caches       []string
	Tokens       auth.TokenSource
	Open         func(host, user string, tokens auth.TokenSource) DBAdmin
}

type pgServer struct {
	name, host, admin string
	earliestRestore   time.Time
}

type pgUnavailable struct {
	msg string
}

func (e *pgUnavailable) Error() string {
	return e.msg
}

func tokenOID(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var c struct {
		OID string `json:"oid"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return ""
	}
	return c.OID
}

func (s *Server) postgres(ctx context.Context) (pgServer, DBAdmin, error) {
	if s.Postgres.Open == nil || s.Postgres.Tokens == nil {
		return pgServer{}, nil, &pgUnavailable{"this shipelle server is not set up to administer Postgres"}
	}
	srv, err := s.findPostgres(ctx)
	if err != nil {
		return pgServer{}, nil, err
	}
	srv.admin = s.Postgres.Admin
	if srv.admin == "" {
		tok, err := s.Postgres.Tokens.Token(ctx)
		if err != nil {
			return pgServer{}, nil, err
		}
		oid := tokenOID(tok)
		err = s.ARM.List(ctx, pgServers+"/"+srv.name+"/administrators", databases.APIVersion, func(raw json.RawMessage) error {
			var v struct {
				Properties struct {
					ObjectID      string `json:"objectId"`
					PrincipalName string `json:"principalName"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			if oid != "" && strings.EqualFold(v.Properties.ObjectID, oid) {
				srv.admin = v.Properties.PrincipalName
			}
			return nil
		})
		if err != nil {
			return pgServer{}, nil, err
		}
		if srv.admin == "" {
			return pgServer{}, nil, &pgUnavailable{"the shipelle server's identity is not an Entra admin of Postgres server " + srv.name + ", so it cannot create databases or roles there; the operator makes it one"}
		}
	}
	return srv, s.Postgres.Open(srv.host, srv.admin, s.Postgres.Tokens), nil
}

func (s *Server) findPostgres(ctx context.Context) (pgServer, error) {
	var found []pgServer
	err := s.ARM.List(ctx, pgServers, databases.APIVersion, func(raw json.RawMessage) error {
		var v struct {
			Name       string `json:"name"`
			Properties struct {
				FQDN   string `json:"fullyQualifiedDomainName"`
				Backup struct {
					Earliest arm.Time `json:"earliestRestoreDate"`
				} `json:"backup"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if s.Postgres.Server == "" || strings.EqualFold(v.Name, s.Postgres.Server) {
			found = append(found, pgServer{name: v.Name, host: v.Properties.FQDN, earliestRestore: v.Properties.Backup.Earliest.Time})
		}
		return nil
	})
	if err != nil {
		return pgServer{}, err
	}
	switch {
	case len(found) == 0:
		return pgServer{}, &pgUnavailable{"no Postgres server in env " + s.Env}
	case len(found) > 1:
		return pgServer{}, &pgUnavailable{"env " + s.Env + " has more than one Postgres server; SHIPELLE_SERVER_POSTGRES_SERVER names the one shipelle db uses"}
	case found[0].host == "":
		return pgServer{}, &pgUnavailable{"Postgres server " + found[0].name + " has no host name yet"}
	}
	return found[0], nil
}

func (s *Server) pgFail(w http.ResponseWriter, action, db, app string, caller Caller, err error) {
	var u *pgUnavailable
	var limited *AuthError
	switch {
	case errors.As(err, &limited):
		s.armFail(w, action, app, caller, err)
	case errors.As(err, &u):
		s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "app", app, "reason", u.msg)
		fail(w, http.StatusConflict, u.msg)
	case errors.Is(err, pgadmin.ErrRoleStays), errors.Is(err, pgadmin.ErrNotMade):
		s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "app", app, "reason", err.Error())
		fail(w, http.StatusConflict, err.Error())
	case errors.Is(err, pgadmin.ErrNoDatabase):
		fail(w, http.StatusNotFound, "database "+db+" not found in env "+s.Env+": shipelle db create "+db+" first")
	case errors.Is(err, pgadmin.ErrDatabaseName), errors.Is(err, pgadmin.ErrRole):
		fail(w, http.StatusBadRequest, err.Error())
	default:
		s.Log.Error(action, "caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "app", app, "error", err.Error())
		fail(w, http.StatusBadGateway, action+" failed: "+err.Error())
	}
}

func databaseURL(host, db, user, role string) string {
	q := url.Values{"sslmode": {"require"}}
	if role == pgadmin.SchemaAdmin {
		q.Set("options", "-c role="+pgadmin.Group(db, role))
	}
	u := url.URL{Scheme: "postgres", User: url.User(user), Host: host + ":" + strconv.Itoa(pgadmin.Port), Path: "/" + db, RawQuery: strings.ReplaceAll(q.Encode(), "+", "%20")}
	return u.String()
}

func databaseVars(host, db, user, role string) []any {
	vars := []any{
		map[string]string{"name": "PGHOST", "value": host},
		map[string]string{"name": "PGPORT", "value": strconv.Itoa(pgadmin.Port)},
		map[string]string{"name": "PGDATABASE", "value": db},
		map[string]string{"name": "PGUSER", "value": user},
		map[string]string{"name": "PGSSLMODE", "value": "require"},
	}
	if role == pgadmin.SchemaAdmin {
		vars = append(vars, map[string]string{"name": "PGOPTIONS", "value": "-c role=" + pgadmin.Group(db, role)})
	}
	return append(vars, map[string]string{"name": "DATABASE_URL", "value": databaseURL(host, db, user, role)})
}

func attachedVars(tags map[string]string, app string) []any {
	db, host := tags[databaseTag], tags[databaseHostTag]
	if db == "" || host == "" {
		return nil
	}
	role := tags[databaseRoleTag]
	if role == "" {
		role = pgadmin.Writer
	}
	return databaseVars(host, db, app, role)
}

func isDatabaseVar(name string) bool {
	for _, n := range databaseVarNames {
		if n == name {
			return true
		}
	}
	return false
}

func withDatabaseEnv(c map[string]any, vars []any) {
	old, _ := c["env"].([]any)
	out := []any{}
	for _, e := range old {
		if name, ref := envEntry(e); ref || !isDatabaseVar(name) {
			out = append(out, e)
		}
	}
	c["env"] = append(out, vars...)
}

func secretDatabaseVars(containers []map[string]any) []string {
	var out []string
	for _, c := range containers {
		env, _ := c["env"].([]any)
		for _, e := range env {
			if name, ref := envEntry(e); ref && isDatabaseVar(name) {
				out = append(out, name)
			}
		}
	}
	return out
}

func varNames(vars []any) []string {
	out := []string{}
	for _, v := range vars {
		name, _ := envEntry(v)
		out = append(out, name)
	}
	return out
}

type dbApp struct {
	Tags     map[string]string `json:"tags"`
	Identity struct {
		PrincipalID string `json:"principalId"`
	} `json:"identity"`
	Properties struct {
		Template struct {
			Containers     []map[string]any `json:"containers"`
			InitContainers []map[string]any `json:"initContainers"`
			Volumes        []map[string]any `json:"volumes"`
		} `json:"template"`
	} `json:"properties"`
}

func (s *Server) createDatabase(w http.ResponseWriter, r *http.Request, caller Caller) {
	db := r.PathValue("db")
	if err := pgadmin.CheckDatabase(db); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	srv, admin, err := s.postgres(r.Context())
	if err != nil {
		s.pgFail(w, "db.create", db, "", caller, err)
		return
	}
	created, err := admin.Create(r.Context(), db)
	if err != nil {
		s.pgFail(w, "db.create", db, "", caller, err)
		return
	}
	s.audit("db.create", caller, "", "database", db, "server", srv.name, "created", created)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "database": db, "server": srv.name, "created": created})
}

type dbBody struct {
	App  string `json:"app"`
	Role string `json:"role"`
}

func (s *Server) dbTarget(w http.ResponseWriter, r *http.Request, caller Caller, action, verb string) (string, dbBody, dbApp, bool) {
	db := r.PathValue("db")
	var body dbBody
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "body must be {\"app\": \"<app>\", \"role\": \"schema_admin|writer|reader\"}")
		return "", body, dbApp{}, false
	}
	if !s.requestAppWithinLimit(w, action, body.App, caller) {
		return "", body, dbApp{}, false
	}
	if err := pgadmin.CheckDatabase(db); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return "", body, dbApp{}, false
	}
	a, ok := s.managedApp(w, r, caller, action, verb, body.App)
	return db, body, a, ok
}

func (s *Server) managedApp(w http.ResponseWriter, r *http.Request, caller Caller, action, verb, app string) (dbApp, bool) {
	if err := secretname.CheckApp(app); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return dbApp{}, false
	}
	if s.failProtected(w, action, app, caller, protectedRefusal(verb, app, apps.SelfProtection(app, s.Self))) {
		return dbApp{}, false
	}
	var a dbApp
	if err := s.ARM.Get(r.Context(), appPath(app), appsAPI, &a); err != nil {
		err = s.orSandbox(r.Context(), verb, app, err)
		if errors.Is(err, arm.ErrNotFound) {
			fail(w, http.StatusNotFound, "app "+app+" not found in env "+s.Env+": shipelle deploy it first")
			return a, false
		}
		s.armFail(w, action, app, caller, err)
		return a, false
	}
	if s.failProtected(w, action, app, caller, protectedRefusal(verb, app, apps.Protection(app, a.Tags, s.Self))) {
		return a, false
	}
	if len(a.Properties.Template.Containers) == 0 {
		fail(w, http.StatusBadGateway, "app "+app+" has no containers")
		return a, false
	}
	return a, true
}

func (s *Server) rollDatabase(ctx context.Context, app string, a dbApp, tags map[string]string, vars []any) (string, int, error) {
	for _, c := range a.Properties.Template.Containers {
		withDatabaseEnv(c, vars)
	}
	return s.rollApp(ctx, app, a, tags)
}

func (s *Server) rollApp(ctx context.Context, app string, a dbApp, tags map[string]string) (string, int, error) {
	suffix := revisionSuffix(time.Now())
	template := map[string]any{"containers": a.Properties.Template.Containers, "revisionSuffix": suffix}
	withInits(template, a.Properties.Template.InitContainers, a.Properties.Template.Containers)
	if a.Properties.Template.Volumes != nil {
		template["volumes"] = a.Properties.Template.Volumes
	}
	status, err := s.ARM.Do(ctx, http.MethodPatch, appPath(app), appsAPI, map[string]any{"tags": tags, "properties": map[string]any{"template": template}}, nil)
	if err == nil {
		err = s.followApp(ctx, app, tags, a.Properties.Template.Containers, a.Properties.Template.Volumes, nil)
	}
	return app + "--" + suffix, status, err
}

func (s *Server) attachDatabase(w http.ResponseWriter, r *http.Request, caller Caller) {
	db, body, a, ok := s.dbTarget(w, r, caller, "db.attach", "attach a database to")
	if !ok {
		return
	}
	app, role := body.App, body.Role
	if role == "" {
		role = pgadmin.Writer
	}
	if err := pgadmin.CheckRole(role); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if cur := a.Tags[databaseTag]; cur != "" && cur != db {
		fail(w, http.StatusConflict, "app "+app+" is attached to database "+cur+": shipelle db detach "+cur+" -a "+app+" first")
		return
	}
	if a.Identity.PrincipalID == "" {
		fail(w, http.StatusConflict, "app "+app+" has no managed identity of its own yet: run shipelle deploy for it once, then attach")
		return
	}
	if names := secretDatabaseVars(a.Properties.Template.Containers); len(names) > 0 {
		fail(w, http.StatusConflict, "app "+app+" has secrets named "+strings.Join(names, ", ")+", which shipelle db attach sets: shipelle secrets unset them first")
		return
	}
	srv, admin, err := s.postgres(r.Context())
	if err != nil {
		s.pgFail(w, "db.attach", db, app, caller, err)
		return
	}
	p := pgadmin.Principal{Name: app, ObjectID: a.Identity.PrincipalID, Type: pgadmin.Service}
	if err := s.grantWithSchedules(r.Context(), admin, db, p, role); err != nil {
		s.pgFail(w, "db.attach", db, app, caller, err)
		return
	}
	tags := map[string]string{}
	for k, v := range a.Tags {
		tags[k] = v
	}
	tags[databaseTag], tags[databaseRoleTag], tags[databaseHostTag] = db, role, srv.host
	vars := databaseVars(srv.host, db, app, role)
	revision, status, err := s.rollDatabase(r.Context(), app, a, tags, vars)
	if err != nil {
		s.armFail(w, "db.attach", app, caller, err)
		return
	}
	s.audit("db.attach", caller, app, "database", db, "server", srv.name, "role", role, "principalId", a.Identity.PrincipalID, "revision", revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "database": db, "app": app, "role": role, "user": app, "host": srv.host, "vars": varNames(vars), "revision": revision, "state": state(status)})
}

func (s *Server) detachDatabase(w http.ResponseWriter, r *http.Request, caller Caller) {
	db, body, a, ok := s.dbTarget(w, r, caller, "db.detach", "detach a database from")
	if !ok {
		return
	}
	app := body.App
	if cur := a.Tags[databaseTag]; caller.Apps == nil && cur != "" && cur != db {
		fail(w, http.StatusConflict, "app "+app+" is attached to database "+cur+", not "+db)
		return
	}
	srv, admin, err := s.postgres(r.Context())
	if err == nil && caller.Apps != nil && !attachedTo(a.Tags, srv.name, db) {
		err = s.databaseRefusal(caller, db, app+" is not attached to")
	}
	if err != nil {
		s.pgFail(w, "db.detach", db, app, caller, err)
		return
	}
	revoked, err := s.revokeWithSchedules(r.Context(), admin, db, app)
	if err != nil {
		s.pgFail(w, "db.detach", db, app, caller, err)
		return
	}
	tags := map[string]string{}
	for k, v := range a.Tags {
		if k != databaseTag && k != databaseRoleTag && k != databaseHostTag {
			tags[k] = v
		}
	}
	revision, status, err := s.rollDatabase(r.Context(), app, a, tags, nil)
	if err != nil {
		s.armFail(w, "db.detach", app, caller, err)
		return
	}
	s.audit("db.detach", caller, app, "database", db, "revoked", revoked, "revision", revision)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "database": db, "app": app, "revoked": revoked, "revision": revision, "state": state(status)})
}
