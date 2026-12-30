package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/auth"
	"github.com/orbelle/shipelle/internal/env"
)

const (
	Setting    = "SHIPELLE_SERVER_SANDBOX_GROUPS"
	APIVersion = "2026-02-01-preview"
	TokenScope = "https://management.azuredevcompute.io/.default"
	readLimit  = 20 * time.Second
)

type Group struct {
	Region string
	Name   string
}

type Sandbox struct {
	ID      string            `json:"id"`
	Group   string            `json:"group"`
	Region  string            `json:"region"`
	Labels  map[string]string `json:"labels,omitempty"`
	CPU     string            `json:"cpu,omitempty"`
	Memory  string            `json:"memory,omitempty"`
	Disk    string            `json:"disk,omitempty"`
	State   string            `json:"state,omitempty"`
	Created time.Time         `json:"created,omitzero"`
}

type Unread struct {
	Group string `json:"group"`
	Error string `json:"error"`
	Cause error  `json:"-"`
}

var groupEntry = regexp.MustCompile(`^([a-z0-9]+)/([A-Za-z0-9][A-Za-z0-9._-]{0,89})$`)

func ParseGroups(raw string) ([]Group, error) {
	var out []Group
	seen := map[string]bool{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		m := groupEntry.FindStringSubmatch(entry)
		if m == nil {
			return nil, fmt.Errorf("%s: %q is not <region>/<sandbox group>, such as australiaeast/workers", Setting, entry)
		}
		name := strings.ToLower(m[2])
		if seen[name] {
			return nil, fmt.Errorf("%s names sandbox group %s twice", Setting, m[2])
		}
		seen[name] = true
		out = append(out, Group{Region: m[1], Name: m[2]})
	}
	return out, nil
}

type Reader struct {
	Groups []Group
	URL    string
	Scope  env.Scope
	Tokens auth.TokenSource
	HTTP   *http.Client

	Creating sync.Mutex

	mu   sync.Mutex
	last map[string][]Sandbox
}

func (r *Reader) base(g Group) string {
	if r.URL != "" {
		return r.URL
	}
	return "https://management." + g.Region + ".azuredevcompute.io"
}

func (r *Reader) List(ctx context.Context) ([]Sandbox, []Unread) {
	ctx, cancel := context.WithTimeout(ctx, readLimit)
	defer cancel()
	lists := make([][]Sandbox, len(r.Groups))
	errs := make([]error, len(r.Groups))
	var wg sync.WaitGroup
	for i, g := range r.Groups {
		wg.Go(func() { lists[i], errs[i] = r.group(ctx, g) })
	}
	wg.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[string][]Sandbox{}
	}
	out, unread := []Sandbox{}, []Unread{}
	for i, g := range r.Groups {
		if errs[i] != nil {
			unread = append(unread, Unread{Group: g.Name, Error: reason(errs[i]), Cause: errs[i]})
			continue
		}
		r.last[g.Name] = lists[i]
		out = append(out, lists[i]...)
	}
	return out, unread
}

func (r *Reader) GroupOf(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for group, list := range r.last {
		for _, s := range list {
			if s.ID == id {
				return group
			}
		}
	}
	return ""
}

func reason(err error) string {
	switch {
	case errors.Is(err, auth.ErrSignedOut):
		return "the shipelle server's identity was refused by Azure"
	case errors.Is(err, context.DeadlineExceeded):
		return "Azure did not answer in time"
	}
	return err.Error()
}

func (r *Reader) group(ctx context.Context, g Group) ([]Sandbox, error) {
	c := arm.Client{BaseURL: r.base(g), Scope: r.Scope, Tokens: r.Tokens, HTTP: r.HTTP}
	var out []Sandbox
	err := c.List(ctx, "/sandboxGroups/"+g.Name+"/sandboxes", APIVersion, func(raw json.RawMessage) error {
		var v struct {
			ID        string            `json:"id"`
			State     string            `json:"state"`
			Labels    map[string]string `json:"labels"`
			CreatedAt arm.Time          `json:"createdAt"`
			Resources struct {
				CPU    string `json:"cpu"`
				Memory string `json:"memory"`
				Disk   string `json:"disk"`
			} `json:"resources"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		out = append(out, Sandbox{ID: v.ID, Group: g.Name, Region: g.Region, Labels: v.Labels, CPU: v.Resources.CPU, Memory: v.Resources.Memory, Disk: v.Resources.Disk, State: v.State, Created: v.CreatedAt.Time})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.Before(out[j].Created)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
