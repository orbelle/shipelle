package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/pgadmin"
	"github.com/orbelle/shipelle/internal/secretname"
)

var (
	upnLocal         = regexp.MustCompile(`^[a-z0-9][a-z0-9._%+-]{0,63}$`)
	scheduleUserName = regexp.MustCompile(`^[a-z0-9-]+\.[a-z][a-z0-9]{0,14}\.d[a-z0-9]+$`)
)

func (s *Server) peopleDomain() string {
	return s.Postgres.PeopleDomain
}

func (s *Server) checkPerson(upn string) string {
	local, domain, ok := strings.Cut(upn, "@")
	if !ok || !upnLocal.MatchString(local) || strings.Contains(local, "..") || s.peopleDomain() == "" || domain != s.peopleDomain() {
		return "a person is named by their sign-in, a lowercase @" + s.peopleDomain() + " address"
	}
	return ""
}

type dbUser struct {
	Name     string `json:"name"`
	Role     string `json:"role"`
	Kind     string `json:"kind"`
	Attached bool   `json:"attached"`
}

func kindOf(who string) string {
	if strings.Contains(who, "@") {
		return "person"
	}
	if scheduleUserName.MatchString(who) {
		return "schedule"
	}
	return "app"
}

func (s *Server) userPrincipal(w http.ResponseWriter, r *http.Request, caller Caller, action, db, who string, create bool) (pgadmin.Principal, bool) {
	if kindOf(who) == "person" {
		if msg := s.checkPerson(who); msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return pgadmin.Principal{}, false
		}
		p := pgadmin.Principal{Name: who, Type: pgadmin.Person}
		if !create {
			return p, true
		}
		id, err := s.Entra.Graph.person(r.Context(), who)
		switch {
		case errors.Is(err, errNoPerson):
			fail(w, http.StatusNotFound, "nobody signs in as "+who+" in the environment's Entra tenant")
			return pgadmin.Principal{}, false
		case graphDenied(err):
			msg := "the shipelle server cannot look people up in Entra: its identity needs the Microsoft Graph permission User.ReadBasic.All, which the operator grants"
			s.Log.Warn(action+" refused", append([]any{"caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "who", who, "reason", msg}, graphRefusal(err)...)...)
			fail(w, http.StatusConflict, msg)
			return pgadmin.Principal{}, false
		case err != nil:
			s.Log.Error(action, "caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "who", who, "error", err.Error())
			fail(w, http.StatusBadGateway, action+" failed: "+err.Error())
			return pgadmin.Principal{}, false
		}
		p.ObjectID = id
		return p, true
	}
	if err := secretname.CheckApp(who); err != nil {
		fail(w, http.StatusBadRequest, "who must be a person's @"+s.peopleDomain()+" sign-in or an app name: "+err.Error())
		return pgadmin.Principal{}, false
	}
	if s.failProtected(w, action, who, caller, protectedRefusal("give a database role to", who, apps.SelfProtection(who, s.Self))) {
		return pgadmin.Principal{}, false
	}
	var a dbApp
	if err := s.ARM.Get(r.Context(), appPath(who), appsAPI, &a); err != nil {
		if action != "db.users.remove" {
			err = s.orSandbox(r.Context(), "give a database role to", who, err)
		}
		if errors.Is(err, arm.ErrNotFound) && !create {
			return pgadmin.Principal{Name: who, Type: pgadmin.Service}, true
		}
		if errors.Is(err, arm.ErrNotFound) {
			fail(w, http.StatusNotFound, "app "+who+" not found in env "+s.Env+": shipelle deploy it first")
			return pgadmin.Principal{}, false
		}
		s.armFail(w, action, who, caller, err)
		return pgadmin.Principal{}, false
	}
	if s.failProtected(w, action, who, caller, protectedRefusal("give a database role to", who, apps.Protection(who, a.Tags, s.Self))) {
		return pgadmin.Principal{}, false
	}
	if a.Tags[databaseTag] == db {
		fail(w, http.StatusConflict, "app "+who+" is attached to database "+db+" by shipelle db attach: change it with shipelle db attach "+db+" -a "+who+" --role <role>, or shipelle db detach "+db+" -a "+who)
		return pgadmin.Principal{}, false
	}
	if create && a.Identity.PrincipalID == "" {
		fail(w, http.StatusConflict, "app "+who+" has no managed identity of its own yet: run shipelle deploy for it once")
		return pgadmin.Principal{}, false
	}
	return pgadmin.Principal{Name: who, ObjectID: a.Identity.PrincipalID, Type: pgadmin.Service}, true
}

func memberRole(members []pgadmin.Member, who string) string {
	for _, m := range members {
		if m.Name == who {
			return m.Role
		}
	}
	return ""
}

func ownsRole(ctx context.Context, admin DBAdmin, app, principalID string) (bool, error) {
	if principalID == "" {
		return false, nil
	}
	owner, err := admin.Owner(ctx, app)
	return strings.EqualFold(owner, principalID), err
}

func (s *Server) dbAdmin(w http.ResponseWriter, r *http.Request, caller Caller, action, db, who string) (DBAdmin, []pgadmin.Member, bool) {
	if err := pgadmin.CheckDatabase(db); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	srv, admin, err := s.postgres(r.Context())
	if err == nil {
		err = s.databaseWithinLimit(r.Context(), caller, srv.name, db)
	}
	if err != nil {
		s.pgFail(w, action, db, who, caller, err)
		return nil, nil, false
	}
	members, err := admin.Members(r.Context(), db)
	if err != nil {
		s.pgFail(w, action, db, who, caller, err)
		return nil, nil, false
	}
	return admin, members, true
}

func (s *Server) listDatabaseUsers(w http.ResponseWriter, r *http.Request, caller Caller) {
	db := r.PathValue("db")
	_, members, ok := s.dbAdmin(w, r, caller, "db.users.list", db, "")
	if !ok {
		return
	}
	attached := map[string]bool{}
	err := s.ARM.List(r.Context(), "/providers/Microsoft.App/containerApps", appsAPI, func(raw json.RawMessage) error {
		var a struct {
			Name string            `json:"name"`
			Tags map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if a.Tags[databaseTag] == db {
			attached[a.Name] = true
		}
		return nil
	})
	if err != nil {
		s.armFail(w, "db.users.list", "", caller, err)
		return
	}
	users := []dbUser{}
	for _, m := range members {
		app, _, _ := strings.Cut(m.Name, ".")
		users = append(users, dbUser{Name: m.Name, Role: m.Role, Kind: kindOf(m.Name), Attached: kindOf(m.Name) != "person" && attached[app]})
	}
	s.Log.Info("db.users.list", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "database", db, "users", len(users))
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "database": db, "users": users})
}

func (s *Server) addDatabaseUser(w http.ResponseWriter, r *http.Request, caller Caller) {
	db := r.PathValue("db")
	var body struct {
		Who  string `json:"who"`
		Role string `json:"role"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Who == "" {
		fail(w, http.StatusBadRequest, "body must be {\"who\": \"<upn or app>\", \"role\": \"schema_admin|writer|reader\"}")
		return
	}
	s.grantUser(w, r, caller, "db.users.add", db, strings.ToLower(body.Who), body.Role, true)
}

func (s *Server) setDatabaseUserRole(w http.ResponseWriter, r *http.Request, caller Caller) {
	db := r.PathValue("db")
	var body struct {
		Role string `json:"role"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Role == "" {
		fail(w, http.StatusBadRequest, "body must be {\"role\": \"schema_admin|writer|reader\"}")
		return
	}
	s.grantUser(w, r, caller, "db.users.set-role", db, strings.ToLower(r.PathValue("who")), body.Role, false)
}

func (s *Server) grantUser(w http.ResponseWriter, r *http.Request, caller Caller, action, db, who, role string, add bool) {
	if role == "" {
		role = pgadmin.Writer
	}
	if err := pgadmin.CheckRole(role); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := pgadmin.CheckDatabase(db); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := s.userPrincipal(w, r, caller, action, db, who, add)
	if !ok {
		return
	}
	admin, members, ok := s.dbAdmin(w, r, caller, action, db, who)
	if !ok {
		return
	}
	current := memberRole(members, who)
	if current != "" && p.Type == pgadmin.Service && p.ObjectID != "" {
		own, err := ownsRole(r.Context(), admin, who, p.ObjectID)
		if err != nil {
			s.pgFail(w, action, db, who, caller, err)
			return
		}
		if !own {
			current = ""
		}
	}
	switch {
	case add && current != "":
		fail(w, http.StatusConflict, who+" already has role "+current+" on database "+db+": shipelle db users set-role "+db+" "+who+" <role>")
		return
	case !add && current == "":
		fail(w, http.StatusNotFound, who+" has no role on database "+db+": shipelle db users add "+db+" "+who+" --role "+role)
		return
	}
	give := admin.Grant
	if p.Type == pgadmin.Service {
		give = func(ctx context.Context, db string, p pgadmin.Principal, role string) error {
			return s.grantWithSchedules(ctx, admin, db, p, role)
		}
	}
	if err := give(r.Context(), db, p, role); err != nil {
		s.pgFail(w, action, db, who, caller, err)
		return
	}
	s.audit(action, caller, "", "database", db, "who", who, "kind", kindOf(who), "role", role, "previous", current)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "database": db, "who": who, "kind": kindOf(who), "role": role, "previous": current})
}

func (s *Server) removeDatabaseUser(w http.ResponseWriter, r *http.Request, caller Caller) {
	db, who := r.PathValue("db"), strings.ToLower(r.PathValue("who"))
	if err := pgadmin.CheckDatabase(db); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, ok := s.userPrincipal(w, r, caller, "db.users.remove", db, who, false); !ok {
		return
	}
	admin, members, ok := s.dbAdmin(w, r, caller, "db.users.remove", db, who)
	if !ok {
		return
	}
	current := memberRole(members, who)
	if current == "" {
		fail(w, http.StatusNotFound, who+" has no role on database "+db)
		return
	}
	if _, err := s.revokeWithSchedules(r.Context(), admin, db, who); err != nil {
		s.pgFail(w, "db.users.remove", db, who, caller, err)
		return
	}
	s.audit("db.users.remove", caller, "", "database", db, "who", who, "kind", kindOf(who), "previous", current)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "database": db, "who": who, "kind": kindOf(who), "previous": current})
}
