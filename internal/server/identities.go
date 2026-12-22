package server

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const AppIdentitiesSetting = "SHIPELLE_SERVER_APP_IDENTITIES"

var userAssignedIdentityID = regexp.MustCompile(`(?i)^/subscriptions/[^/]+/resourcegroups/[^/]+/providers/microsoft\.managedidentity/userassignedidentities/([a-z0-9][a-z0-9_-]{2,127})$`)

func ParseAppIdentities(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, entry := range strings.Split(raw, ",") {
		id := strings.TrimSpace(entry)
		if id == "" {
			continue
		}
		m := userAssignedIdentityID.FindStringSubmatch(id)
		if m == nil {
			return nil, fmt.Errorf("%s: %q is not a user-assigned identity resource id (/subscriptions/<id>/resourceGroups/<rg>/providers/Microsoft.ManagedIdentity/userAssignedIdentities/<name>)", AppIdentitiesSetting, id)
		}
		name := strings.ToLower(m[1])
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("%s names identity %s twice", AppIdentitiesSetting, name)
		}
		out[name] = id
	}
	return out, nil
}

func (c Config) AppIdentityMap() map[string]string {
	ids, err := ParseAppIdentities(c.AppIdentities)
	if err != nil {
		return map[string]string{}
	}
	return ids
}

func identityName(id string) string {
	return id[strings.LastIndex(id, "/")+1:]
}

func (s *Server) namedIdentities(names []string) ([]string, string) {
	ids := make([]string, 0, len(names))
	for _, n := range names {
		id, ok := s.AppIdentities[strings.ToLower(n)]
		if !ok {
			return nil, fmt.Sprintf("identities: %s is not on this shipelle server's allow list for env %s (%s); %s", n, s.Env, AppIdentitiesSetting, s.allowedIdentities())
		}
		ids = append(ids, id)
	}
	return ids, ""
}

func (s *Server) allowedIdentities() string {
	if len(s.AppIdentities) == 0 {
		return "it allows none"
	}
	names := make([]string, 0, len(s.AppIdentities))
	for n := range s.AppIdentities {
		names = append(names, n)
	}
	sort.Strings(names)
	return "it allows " + strings.Join(names, ", ")
}

func (a deployedApp) hasIdentities(ids []string) bool {
	for _, id := range ids {
		if !a.hasIdentity(id) {
			return false
		}
	}
	return true
}

func identityBlock(pull string, named []string, existing map[string]any) map[string]any {
	ids := map[string]any{}
	add := func(id string) {
		for k := range ids {
			if strings.EqualFold(k, id) {
				return
			}
		}
		ids[id] = map[string]any{}
	}
	add(pull)
	for _, id := range named {
		add(id)
	}
	keys := make([]string, 0, len(existing))
	for k := range existing {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		add(k)
	}
	return map[string]any{"type": "SystemAssigned,UserAssigned", "userAssignedIdentities": ids}
}
