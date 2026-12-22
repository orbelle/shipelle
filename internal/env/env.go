package env

import (
	"fmt"
	"strings"
)

type Scope struct {
	Name          string
	Subscription  string
	ResourceGroup string
}

func (s Scope) ID() string {
	return "/subscriptions/" + s.Subscription + "/resourceGroups/" + s.ResourceGroup
}

func (s Scope) Path(rel string) (string, error) {
	if rel != "" && !strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("path %q must start with /", rel)
	}
	if strings.ContainsAny(rel, "?#%\\") {
		return "", fmt.Errorf("path %q has a query, fragment, escape or backslash", rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("path %q leaves the resource group", rel)
		}
	}
	return s.ID() + rel, nil
}
