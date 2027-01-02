package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	PeopleSetting = "SHIPELLE_SERVER_DEPLOYERS"
	EveryoneMay   = "everyone who signs in may do everything, `shipelle release` included, except use the server's own secrets, see or replace the key of the health proofs and change the company setting, which are for the admins"
)

type Level int

const (
	Reader Level = iota + 1
	Deployer
	Admin
)

var levels = map[string]Level{"reader": Reader, "deployer": Deployer, "admin": Admin}

func (l Level) String() string {
	for name, level := range levels {
		if level == l {
			return name
		}
	}
	return "none"
}

const maxLimitApps = 100

type Person struct {
	Level Level
	Apps  []string
}

func parseLimit(entry, raw, self string) ([]string, error) {
	apps := strings.Split(raw, "+")
	if len(apps) > maxLimitApps {
		return nil, fmt.Errorf("%s: %q names %d apps: a limit has at most %d", PeopleSetting, entry, len(apps), maxLimitApps)
	}
	for i, app := range apps {
		app = strings.TrimSpace(app)
		switch err := secretname.CheckApp(app); {
		case app == "":
			return nil, fmt.Errorf("%s: %q has an empty app name: write <level>:<app>+<app>, or only the level for no limit", PeopleSetting, entry)
		case err != nil:
			return nil, fmt.Errorf("%s: %q cannot be limited to %q: %w", PeopleSetting, entry, app, err)
		case strings.EqualFold(app, self):
			return nil, fmt.Errorf("%s: %q names %s, the shipelle server's own app, which is outside every limit", PeopleSetting, entry, app)
		case slices.Contains(apps[:i], app):
			return nil, fmt.Errorf("%s: %q names the app %s twice", PeopleSetting, entry, app)
		}
		apps[i] = app
	}
	slices.Sort(apps)
	return apps, nil
}

func ParsePeople(raw, self string) (map[string]Person, error) {
	if raw == "" {
		return nil, nil
	}
	out := map[string]Person{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		cut := strings.LastIndex(entry, "=")
		if cut < 0 {
			return nil, fmt.Errorf("%s: %q has no level: write <address>=<level>, or agent:<name>=<level> for an agent, with the level reader, deployer or admin", PeopleSetting, entry)
		}
		email, name := strings.TrimSpace(entry[:cut]), strings.TrimSpace(entry[cut+1:])
		if name, ok := strings.CutPrefix(email, AgentPrefix); ok {
			if !isAgentName(name) {
				return nil, fmt.Errorf("%s: %q is not the name of an agent: use up to 56 lowercase letters, digits and single hyphens after %s", PeopleSetting, email, AgentPrefix)
			}
		} else if at := strings.LastIndex(email, "@"); at < 1 || at == len(email)-1 || strings.ContainsAny(email, " \t\r\n;") {
			return nil, fmt.Errorf("%s: %q is not one email address", PeopleSetting, email)
		}
		name, limit, limited := strings.Cut(name, ":")
		name = strings.TrimSpace(name)
		level, ok := levels[name]
		if !ok {
			return nil, fmt.Errorf("%s: %q is not a level for %s: use reader, deployer or admin", PeopleSetting, name, email)
		}
		if _, dup := out[email]; dup {
			return nil, fmt.Errorf("%s names %s twice", PeopleSetting, email)
		}
		person := Person{Level: level}
		if limited {
			if level == Admin {
				return nil, fmt.Errorf("%s: %q limits an admin, and an admin cannot be limited: use reader or deployer, or name no apps", PeopleSetting, entry)
			}
			var err error
			if person.Apps, err = parseLimit(entry, limit, self); err != nil {
				return nil, err
			}
		}
		out[email] = person
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s is set but names nobody", PeopleSetting)
	}
	return out, nil
}

func (c Config) peopleAdmins() []string {
	out := []string{}
	for email, person := range c.People {
		if person.Level == Admin {
			out = append(out, email)
		}
	}
	slices.Sort(out)
	return out
}

type about int

const (
	aboutUnsaid about = iota
	aboutNoApp
	aboutPathApp
	aboutRequestApp
	aboutEnv
)

type target struct {
	about about
	app   string
	open  bool
}

var limitedRoutes = map[string]bool{
	"GET /v1/apps":                                    true,
	"GET /v1/apps/{app}":                              true,
	"GET /v1/apps/{app}/logs":                         true,
	"GET /v1/apps/{app}/runs":                         true,
	"GET /v1/apps/{app}/releases":                     true,
	"POST /v1/apps/{app}/create":                      true,
	"POST /v1/apps/{app}/scale":                       true,
	"POST /v1/apps/{app}/restart":                     true,
	"POST /v1/apps/{app}/stop":                        true,
	"POST /v1/apps/{app}/start":                       true,
	"DELETE /v1/apps/{app}":                           true,
	"POST /v1/apps/{app}/images/prune":                true,
	"POST /v1/apps/{app}/certs/{domain}":              true,
	"DELETE /v1/apps/{app}/certs/{domain}":            true,
	"GET /v1/apps/{app}/secrets":                      true,
	"GET /v1/apps/{app}/secrets-export":               true,
	"GET /v1/apps/{app}/secrets-access":               true,
	"PUT /v1/apps/{app}/secrets-access":               true,
	"GET /v1/apps/{app}/secrets/{name}":               true,
	"PUT /v1/apps/{app}/secrets/{name}":               true,
	"DELETE /v1/apps/{app}/secrets/{name}":            true,
	"POST /v1/apps/{app}/secrets/sync":                true,
	"POST /v1/apps/{app}/secrets/deploy":              true,
	"GET /v1/secrets":                                 true,
	"GET /v1/secrets-access":                          true,
	"GET /v1/apps/{app}/volumes":                      true,
	"POST /v1/apps/{app}/volumes":                     true,
	"DELETE /v1/apps/{app}/volumes/{volume}":          true,
	"GET /v1/storage":                                 true,
	"POST /v1/storage/{bucket}":                       true,
	"DELETE /v1/storage/{bucket}":                     true,
	"GET /v1/databases":                               true,
	"POST /v1/databases/{db}/detach":                  true,
	"GET /v1/databases/{db}/backups":                  true,
	"GET /v1/databases/{db}/users":                    true,
	"GET /v1/databases/{db}/connect":                  true,
	"GET /v1/services":                                true,
	"GET /v1/services/{service}":                      true,
	"GET /v1/services/{service}/{dataset}":            true,
	"POST /v1/services/{service}/attach":              true,
	"POST /v1/services/{service}/detach":              true,
	"GET /v1/data":                                    true,
	"GET /v1/data/{dataset}":                          true,
	"POST /v1/data/{dataset}/attach":                  true,
	"POST /v1/data/{dataset}/detach":                  true,
	"/v1/proxy/{service}/{app}/{path...}":             true,
	"POST /v1/apps/{app}/redis":                       true,
	"DELETE /v1/apps/{app}/redis":                     true,
	"POST /v1/registry/token":                         true,
	"POST /v1/apps/{app}/deploy":                      true,
	"POST /v1/apps/{app}/canary":                      true,
	"POST /v1/apps/{app}/rollback":                    true,
	"POST /v1/apps/{app}/releases/{version}/rollback": true,
	"POST /v1/apps/{app}/proof":                       true,
	"GET /v1/requests":                                true,
	"GET /v1/requests/{request}":                      true,
	"POST /v1/apps/{app}/tokens":                      true,
	"GET /v1/apps/{app}/tokens":                       true,
	"DELETE /v1/apps/{app}/tokens/{id}":               true,
	"GET /v1/apps/{app}/exec":                         true,
	"POST /v1/apps/{app}/exec":                        true,
}

func (c Caller) entry() string {
	if c.TokenMaker != "" {
		return c.TokenMaker
	}
	return c.Name
}

func (s *Server) limitOf(who string) []string {
	return s.People[strings.ToLower(who)].Apps
}

func (s *Server) withinLimit(who string, t target) error {
	apps := s.limitOf(who)
	if apps == nil || t.about == aboutNoApp {
		return nil
	}
	why := "this is not open to a limited entry"
	switch {
	case t.about == aboutPathApp && !slices.Contains(apps, t.app):
		why = "this is about " + t.app
	case t.open && t.about != aboutUnsaid:
		return nil
	case t.about == aboutEnv:
		why = "this is about the whole environment"
	}
	return s.limitRefusal(who, why)
}

func (s *Server) limitRefusal(who, why string) error {
	return &AuthError{Status: http.StatusForbidden, Reason: who + " is limited to the apps " + strings.Join(s.limitOf(who), ", ") + " in env " + s.Env + " by " + PeopleSetting + ", and " + why}
}

func (s *Server) imageWithinLimit(caller Caller, app, registry, repo string) error {
	own := AppsRepoPrefix + app
	if caller.Apps == nil || sameRegistry(registry, s.Registry.Server) && (repo == own || slices.Contains(s.Registry.Shared, repo)) {
		return nil
	}
	return s.limitRefusal(caller.entry(), "image is "+registry+"/"+repo+", which is neither "+own+" of "+s.Registry.Server+" nor a shared image of "+SharedImagesSetting+"; nothing is changed")
}

func (s *Server) newestWithinLimit(caller Caller, app string, live deployedApp) error {
	for _, c := range live.Properties.Template.Containers {
		registry, repo, _ := storedRelease{Image: c.Image}.source()
		if err := s.imageWithinLimit(caller, app, registry, repo); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) startedWithinLimit(ctx context.Context, caller Caller, app, revision string) error {
	if caller.Apps == nil {
		return nil
	}
	var stored []storedRelease
	if _, err := s.readSetting(ctx, releasesKey(app), &stored); err != nil {
		return err
	}
	i := slices.IndexFunc(stored, func(r storedRelease) bool { return r.Revision == revision })
	if i < 0 {
		return s.limitRefusal(caller.entry(), "the server has no record of the image of "+revision+", so it does not go on with it: run shipelle deploy again; nothing is changed")
	}
	registry, repo, _ := stored[i].source()
	return s.imageWithinLimit(caller, app, registry, repo)
}

func (s *Server) identitiesWithinLimit(caller Caller, app string, named []string, existing deployedApp) error {
	if caller.Apps == nil {
		return nil
	}
	for _, id := range named {
		if !existing.hasIdentity(id) {
			return s.limitRefusal(caller.entry(), "identities names "+identityName(id)+", which "+app+" does not have yet: someone without a limit deploys it with that identity once, and the app keeps it; nothing is changed")
		}
	}
	return nil
}

func (s *Server) allow(email string, need Level, t target) error {
	if err := s.withinLimit(email, t); err != nil {
		return err
	}
	if s.People == nil {
		if strings.HasPrefix(email, AgentPrefix) {
			return &AuthError{Status: http.StatusForbidden, Reason: "no agent is admitted to env " + s.Env + " while " + PeopleSetting + " is unset: an operator names " + email + " there"}
		}
		return nil
	}
	person, ok := s.People[strings.ToLower(email)]
	if !ok {
		return &AuthError{Status: http.StatusForbidden, Reason: email + " is not one of the people of env " + s.Env + ": an operator names them in " + PeopleSetting}
	}
	if person.Level < need {
		return &AuthError{Status: http.StatusForbidden, Reason: email + " has the level " + person.Level.String() + " in env " + s.Env + ", and this needs the level " + need.String()}
	}
	return nil
}
