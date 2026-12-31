package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/databases"
	"github.com/orbelle/shipelle/internal/secretname"
)

func (s *Server) requestAppWithinLimit(w http.ResponseWriter, action, app string, caller Caller) bool {
	if caller.Apps == nil {
		return true
	}
	if err := secretname.CheckApp(app); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return false
	}
	if err := s.withinLimit(caller.Name, target{about: aboutPathApp, app: app, open: true}); err != nil {
		s.armFail(w, action, app, caller, err)
		return false
	}
	return true
}

func attachedTo(tags map[string]string, server, db string) bool {
	host, _, _ := strings.Cut(tags[databaseHostTag], ".")
	return tags[databaseTag] == db && strings.EqualFold(host, server)
}

func (s *Server) insideTags(ctx context.Context, caller Caller) ([]map[string]string, error) {
	var out []map[string]string
	err := s.listApps(ctx, func(a publishedApp) {
		if !caller.outside(a.Name) {
			out = append(out, a.Tags)
		}
	})
	return out, err
}

func (s *Server) databasesWithinLimit(ctx context.Context, caller Caller, dbs []databases.Database) ([]databases.Database, error) {
	if caller.Apps == nil {
		return dbs, nil
	}
	inside, err := s.insideTags(ctx, caller)
	return slices.DeleteFunc(dbs, func(d databases.Database) bool {
		return !slices.ContainsFunc(inside, func(tags map[string]string) bool { return attachedTo(tags, d.Server, d.Name) })
	}), err
}

func (s *Server) databaseWithinLimit(ctx context.Context, caller Caller, server, db string) error {
	found, err := s.databasesWithinLimit(ctx, caller, []databases.Database{{Server: server, Name: db}})
	if err != nil || len(found) > 0 {
		return err
	}
	return s.databaseRefusal(caller, db, "none of them is attached to")
}

func (s *Server) databaseRefusal(caller Caller, db, why string) error {
	return s.limitRefusal(caller.Name, "this is about the database "+db+", which "+why)
}

func (s *Server) attachWithinLimit(caller Caller, service string) error {
	if !caller.outside(service) {
		return nil
	}
	return s.limitRefusal(caller.Name, "this is about "+service+", which only someone without a limit attaches an app to")
}

func (s *Server) attachedWithinLimit(ctx context.Context, caller Caller, service, dataset, app string) error {
	if !caller.outside(service) {
		return nil
	}
	var a publishedApp
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &a); err != nil && !errors.Is(err, arm.ErrNotFound) {
		return err
	}
	svc := Service{Name: service, data: s.Data != nil && service == s.Data.App}
	for _, c := range parseDataSets(a.Tags[svc.setsTag()]) {
		if dataset == "" || c.Dataset == dataset {
			return nil
		}
	}
	return s.limitRefusal(caller.Name, "this is about "+serviceRef(service, dataset)+", which "+app+" is not attached to")
}

func (d *DataService) clientFor(caller Caller) *http.Client {
	if caller.Apps == nil {
		return d.client()
	}
	c := *d.client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
