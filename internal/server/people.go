package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

const (
	PeopleSetting = "SHIPELLE_SERVER_DEPLOYERS"
	EveryoneMay   = "everyone who signs in may do everything, `shipelle release` included, except use the server's own secrets and change the company setting, which are for the admins"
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

func ParsePeople(raw string) (map[string]Level, error) {
	if raw == "" {
		return nil, nil
	}
	out := map[string]Level{}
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
		level, ok := levels[name]
		if !ok {
			return nil, fmt.Errorf("%s: %q is not a level for %s: use reader, deployer or admin", PeopleSetting, name, email)
		}
		if _, dup := out[email]; dup {
			return nil, fmt.Errorf("%s names %s twice", PeopleSetting, email)
		}
		out[email] = level
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s is set but names nobody", PeopleSetting)
	}
	return out, nil
}

func (c Config) peopleAdmins() []string {
	out := []string{}
	for email, level := range c.People {
		if level == Admin {
			out = append(out, email)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Server) allow(email string, need Level) error {
	if s.People == nil {
		if strings.HasPrefix(email, AgentPrefix) {
			return &AuthError{Status: http.StatusForbidden, Reason: "no agent is admitted to env " + s.Env + " while " + PeopleSetting + " is unset: an operator names " + email + " there"}
		}
		return nil
	}
	level, ok := s.People[strings.ToLower(email)]
	if !ok {
		return &AuthError{Status: http.StatusForbidden, Reason: email + " is not one of the people of env " + s.Env + ": an operator names them in " + PeopleSetting}
	}
	if level < need {
		return &AuthError{Status: http.StatusForbidden, Reason: email + " has the level " + level.String() + " in env " + s.Env + ", and this needs the level " + need.String()}
	}
	return nil
}
