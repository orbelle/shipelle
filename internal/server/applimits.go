package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/apps"
)

const (
	AppMaxCountSetting    = "SHIPELLE_SERVER_APP_MAX_COUNT"
	AppMaxCPUSetting      = "SHIPELLE_SERVER_APP_MAX_CPU"
	AppMaxMemorySetting   = "SHIPELLE_SERVER_APP_MAX_MEMORY"
	AppMaxReplicasSetting = "SHIPELLE_SERVER_APP_MAX_REPLICAS"
	overLimit             = "over_limit"
)

type AppLimits struct {
	Count    int
	CPU      float64
	Memory   float64
	Replicas int
}

func parseAppLimits(getenv func(string) string) (AppLimits, error) {
	var l AppLimits
	var err error
	if l.Count, err = wholeLimit(getenv, AppMaxCountSetting); err != nil {
		return AppLimits{}, err
	}
	if l.CPU, err = cpuLimit(getenv, AppMaxCPUSetting); err != nil {
		return AppLimits{}, err
	}
	if l.Memory, err = memoryLimit(getenv, AppMaxMemorySetting); err != nil {
		return AppLimits{}, err
	}
	if l.Replicas, err = wholeLimit(getenv, AppMaxReplicasSetting); err != nil {
		return AppLimits{}, err
	}
	return l, nil
}

func (l AppLimits) shown() map[string]any {
	out := map[string]any{}
	if l.Count > 0 {
		out["count"] = l.Count
	}
	if l.CPU > 0 {
		out["cpu"] = l.CPU
	}
	if l.Memory > 0 {
		out["memory"] = decimal(l.Memory) + "Gi"
	}
	if l.Replicas > 0 {
		out["replicas"] = l.Replicas
	}
	return out
}

type appLimitError struct{ msg string }

func (e *appLimitError) Error() string { return e.msg }

func (s *Server) failOverLimit(w http.ResponseWriter, action, app string, caller Caller, err error) bool {
	var over *appLimitError
	if !errors.As(err, &over) {
		return false
	}
	s.Log.Warn(action+" refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "reason", over.msg)
	writeJSON(w, http.StatusConflict, map[string]string{"error": over.msg, "code": overLimit})
	return true
}

type appSize struct {
	cpu, memory float64
	min, max    int
}

func (z appSize) String() string {
	return fmt.Sprintf("cpu %s, memory %sGi and a maximum of %d replicas", decimal(z.cpu), decimal(z.memory), z.max)
}

func (z appSize) noLargerThan(now appSize) bool {
	return z.cpu <= now.cpu && z.memory <= now.memory && z.max <= now.max
}

func (z appSize) smallerThan(now appSize) bool {
	return z.noLargerThan(now) && (z.cpu < now.cpu || z.memory < now.memory || z.max < now.max || z.min < now.min)
}

func configuredSize(cfg appconfig.Config) appSize {
	var z appSize
	z.cpu, z.memory = sandboxCoresAndGi(cfg)
	z.min, z.max = replicas(cfg)
	return z
}

func (s *Server) sizeOf(ctx context.Context, app, revision string) (appSize, error) {
	path := appPath(app)
	if revision != "" {
		path += "/revisions/" + revision
	}
	var a struct {
		Properties struct {
			Template struct {
				Containers []struct {
					Resources struct {
						CPU    float64 `json:"cpu"`
						Memory string  `json:"memory"`
					} `json:"resources"`
				} `json:"containers"`
				Scale struct {
					MinReplicas int  `json:"minReplicas"`
					MaxReplicas *int `json:"maxReplicas"`
				} `json:"scale"`
			} `json:"template"`
		} `json:"properties"`
	}
	if err := s.ARM.Get(ctx, path, appsAPI, &a); err != nil {
		return appSize{}, err
	}
	t := a.Properties.Template
	z := appSize{min: t.Scale.MinReplicas, max: defaultMaxReplicas}
	if t.Scale.MaxReplicas != nil {
		z.max = *t.Scale.MaxReplicas
	}
	for _, c := range t.Containers {
		gi, _ := strconv.ParseFloat(strings.TrimSuffix(c.Resources.Memory, "Gi"), 64)
		z.cpu += c.Resources.CPU
		z.memory += gi
	}
	return z, nil
}

func (a deployedApp) routedBeforeLatest() string {
	if name := a.routed(); name != a.Properties.LatestRevisionName {
		return name
	}
	return ""
}

func (l AppLimits) above(z appSize) []string {
	var over []string
	if l.CPU > 0 && z.cpu > l.CPU {
		over = append(over, fmt.Sprintf("cpu %s is above %s=%s", decimal(z.cpu), AppMaxCPUSetting, decimal(l.CPU)))
	}
	if l.Memory > 0 && z.memory > l.Memory {
		over = append(over, fmt.Sprintf("memory %sGi is above %s=%sGi", decimal(z.memory), AppMaxMemorySetting, decimal(l.Memory)))
	}
	if l.Replicas > 0 && z.max > l.Replicas {
		over = append(over, fmt.Sprintf("a maximum of %d replicas is above %s=%d", z.max, AppMaxReplicasSetting, l.Replicas))
	}
	return over
}

func (s *Server) tooLarge(what string, over []string, uses string) error {
	return &appLimitError{what + " would be larger than the operator of env " + s.Env + " allows: " + strings.Join(over, ", and ") + ". " + uses + ". The operator can raise the limit; nothing is changed"}
}

func usesNow(now appSize) string { return "The app has " + now.String() + " now" }

func (s *Server) deployWithinLimits(ctx context.Context, app string, cfg appconfig.Config, exists bool, serving string) error {
	next := configuredSize(cfg)
	over := s.AppLimits.above(next)
	if len(over) == 0 {
		return nil
	}
	uses := "The app is new and uses nothing yet"
	if exists {
		now, err := s.sizeOf(ctx, app, serving)
		if err != nil || next.smallerThan(now) {
			return err
		}
		uses = usesNow(now)
	}
	return s.tooLarge("app "+app, over, uses)
}

func (s *Server) scaleWithinLimits(ctx context.Context, app string, min, max int) error {
	over := AppLimits{Replicas: s.AppLimits.Replicas}.above(appSize{max: max})
	if len(over) == 0 {
		return nil
	}
	var live deployedApp
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &live); err != nil {
		return err
	}
	now, err := s.sizeOf(ctx, app, live.routedBeforeLatest())
	if err != nil {
		return err
	}
	next := now
	next.min, next.max = min, max
	if next.smallerThan(now) {
		return nil
	}
	return s.tooLarge("app "+app, over, usesNow(now))
}

func (s *Server) revisionWithinLimits(ctx context.Context, app, revision, serving string, allowed func(next, now appSize) bool) error {
	if s.AppLimits == (AppLimits{Count: s.AppLimits.Count}) {
		return nil
	}
	next, err := s.sizeOf(ctx, app, revision)
	if err != nil {
		return err
	}
	over := s.AppLimits.above(next)
	if len(over) == 0 {
		return nil
	}
	now, err := s.sizeOf(ctx, app, serving)
	if err != nil || allowed(next, now) {
		return err
	}
	return s.tooLarge("app "+app+" with its revision "+revision, over, usesNow(now))
}

type appPlaces struct {
	sync.Mutex
	making map[string]int
}

func (s *Server) placeForNewApp(ctx context.Context, app string) (free func(), err error) {
	limit := s.AppLimits.Count
	if limit == 0 {
		return func() {}, nil
	}
	s.places.Lock()
	defer s.places.Unlock()
	taken := map[string]bool{}
	err = s.ARM.List(ctx, "/providers/Microsoft.App/containerApps", appsAPI, func(raw json.RawMessage) error {
		var a struct {
			Name string            `json:"name"`
			Tags map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if apps.Ownership(a.Name, a.Tags, s.Self) == "" {
			taken[a.Name] = true
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s=%d limits the container apps in env %s, and they could not be counted: %v; nothing is changed", AppMaxCountSetting, limit, s.Env, err)
	}
	for name := range s.places.making {
		taken[name] = true
	}
	if !taken[app] && len(taken) >= limit {
		return nil, &appLimitError{fmt.Sprintf("there is no room for a new app %s: %s=%d, and env %s has %d container apps that shipelle made, with those that are stopped or being made now. The operator can raise the limit, or an app that is not needed can be destroyed; nothing is changed", app, AppMaxCountSetting, limit, s.Env, len(taken))}
	}
	s.places.making[app]++
	return func() {
		s.places.Lock()
		defer s.places.Unlock()
		if s.places.making[app]--; s.places.making[app] == 0 {
			delete(s.places.making, app)
		}
	}, nil
}
