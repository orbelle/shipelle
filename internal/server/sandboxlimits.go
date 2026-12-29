package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/orbelle/shipelle/internal/appconfig"
	"github.com/orbelle/shipelle/internal/sandboxes"
)

const (
	SandboxMaxCountSetting  = "SHIPELLE_SERVER_SANDBOX_MAX_COUNT"
	SandboxMaxCPUSetting    = "SHIPELLE_SERVER_SANDBOX_MAX_CPU"
	SandboxMaxMemorySetting = "SHIPELLE_SERVER_SANDBOX_MAX_MEMORY"
)

type SandboxLimits struct {
	Count  int
	CPU    float64
	Memory float64
}

type sandboxLimitError struct{ msg string }

func (e *sandboxLimitError) Error() string { return e.msg }

func limitStatus(err error) int {
	var over *sandboxLimitError
	if errors.As(err, &over) {
		return http.StatusConflict
	}
	return http.StatusBadGateway
}

var (
	limitNumber = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	limitMemory = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?Gi$`)
)

func parseSandboxLimits(getenv func(string) string) (SandboxLimits, error) {
	var l SandboxLimits
	if raw := strings.TrimSpace(getenv(SandboxMaxCountSetting)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return SandboxLimits{}, fmt.Errorf("%s=%q is not a whole number of at least 1", SandboxMaxCountSetting, raw)
		}
		l.Count = n
	}
	for _, m := range []struct {
		name, want string
		form       *regexp.Regexp
		into       *float64
	}{
		{SandboxMaxCPUSetting, "a number of cores above 0, such as 4", limitNumber, &l.CPU},
		{SandboxMaxMemorySetting, "a memory size above 0 in Gi, such as 8Gi", limitMemory, &l.Memory},
	} {
		raw := strings.TrimSpace(getenv(m.name))
		if raw == "" {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSuffix(raw, "Gi"), 64)
		if !m.form.MatchString(raw) || err != nil || v <= 0 {
			return SandboxLimits{}, fmt.Errorf("%s=%q is not %s", m.name, raw, m.want)
		}
		*m.into = v
	}
	return l, nil
}

func (l SandboxLimits) checkSize(cfg appconfig.Config) error {
	cores, gi := sandboxCoresAndGi(cfg)
	number := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	var over []string
	if l.CPU > 0 && cores > l.CPU {
		over = append(over, fmt.Sprintf("cpu %s is above %s=%s", number(cores), SandboxMaxCPUSetting, number(l.CPU)))
	}
	if l.Memory > 0 && gi > l.Memory {
		over = append(over, fmt.Sprintf("memory %sGi is above %s=%sGi", number(gi), SandboxMaxMemorySetting, number(l.Memory)))
	}
	if len(over) == 0 {
		return nil
	}
	return &sandboxLimitError{"the sandbox of " + cfg.Name + " is larger than the operator allows: " + strings.Join(over, ", and ") + " (without cpu and memory in " + appconfig.File + " a sandbox has " + number(defaultCPU) + " cores, and 2Gi for each core)"}
}

func (s *Server) sandboxRoom(ctx context.Context, app, revision string) (made sandboxes.Sandbox, err error) {
	limit := s.SandboxLimits.Count
	if limit == 0 {
		return made, nil
	}
	group := s.Sandboxes.Home().Name
	list, err := s.Sandboxes.InHome(ctx)
	if err != nil {
		return made, fmt.Errorf("%s=%d limits the sandboxes in group %s, and they could not be counted: %w", SandboxMaxCountSetting, limit, group, hidden(ctx, err))
	}
	replaces := false
	for _, b := range list {
		if s.Sandboxes.AppOf(b) != app {
			continue
		}
		if b.Labels[sandboxes.RevisionLabel] == revision {
			return b, nil
		}
		replaces = true
	}
	if !replaces && len(list) >= limit {
		return made, &sandboxLimitError{fmt.Sprintf("there is no room for a sandbox of %s: %s=%d, and group %s has %d, with those that are stopped or suspended and those that shipelle did not make", app, SandboxMaxCountSetting, limit, group, len(list))}
	}
	return made, nil
}

func (s *Server) createSandbox(ctx context.Context, app, revision string, n sandboxes.New) (sandboxes.Sandbox, error) {
	if s.SandboxLimits.Count > 0 {
		s.Sandboxes.Creating.Lock()
		defer s.Sandboxes.Creating.Unlock()
		if !s.posts.wanted(sandboxPost, revision) {
			return sandboxes.Sandbox{}, errors.New("the deploy failed before the sandbox was made")
		}
		if made, err := s.sandboxRoom(ctx, app, revision); err != nil || made.ID != "" {
			return made, err
		}
	}
	return s.Sandboxes.Create(ctx, n)
}
