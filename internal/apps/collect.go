package apps

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
)

var Workers = 8

type Collected struct {
	App    App
	Status Status
}

func forEach(ctx context.Context, n, workers int, fn func(context.Context, int) error) error {
	if workers < 1 {
		workers = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	for i := 0; i < n; i++ {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(ctx, i); err != nil {
				once.Do(func() {
					first = err
					cancel()
				})
			}
		}(i)
	}
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

func Collect(ctx context.Context, c arm.Client, self string) ([]Collected, error) {
	var found []containerApp
	err := c.List(ctx, "/providers/Microsoft.App/containerApps", APIVersion, func(raw json.RawMessage) error {
		var a containerApp
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		found = append(found, a)
		return nil
	})
	if err != nil {
		return nil, err
	}
	suffixes := dnsSuffixes(ctx, c)
	now := time.Now()
	out := make([]Collected, len(found))
	err = forEach(ctx, len(found), Workers, func(ctx context.Context, i int) error {
		a := found[i]
		row := rowOf(a, suffixes[a.environment()], self)
		st := Status{Name: a.Name, Image: row.Image, URL: row.URL, URLs: row.URLs, Access: row.Access, Identity: a.Identity.PrincipalID, Ports: a.ports(), Protected: row.Protected, ProtectedBy: row.ProtectedBy, Tags: row.Tags}
		st.Provisioning = ProvisioningOf(a.Name, a.Properties.ProvisioningState, a.SystemData.LastModifiedAt.Time, now)
		if CheckName(a.Name) == nil {
			full, err := statusOf(ctx, c, a, suffixes[a.environment()], self, now)
			switch {
			case err == nil:
				st = full
			case !errors.Is(err, arm.ErrNotFound):
				return err
			}
		}
		for _, r := range st.Revisions {
			if r.Name == row.Revision {
				row.Health, row.Replicas, row.RevisionState = r.Health, r.Replicas, r.State
			}
		}
		out[i] = Collected{App: row, Status: st}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].App.Name < out[j].App.Name })
	return out, nil
}
