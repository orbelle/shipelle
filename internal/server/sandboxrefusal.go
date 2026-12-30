package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/orbelle/shipelle/internal/arm"
)

var refusalName = regexp.MustCompile(`^[A-Za-z0-9_.$'\[\]-]{1,128}$`)

var errUnknownValues = errors.New("the values of the app are not known yet")

type valuesKey struct{}

type appValues func() ([]string, error)

func (s *Server) withValues(ctx context.Context, app string, vars map[string]string) context.Context {
	if ctx.Value(valuesKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, valuesKey{}, appValues(sync.OnceValues(func() ([]string, error) {
		set, err := s.appSecrets(ctx, app)
		return valuesOf(vars, set), err
	})))
}

func withKnownValues(ctx context.Context, vars map[string]string, set appSecretSet) context.Context {
	return context.WithValue(ctx, valuesKey{}, appValues(func() ([]string, error) { return valuesOf(vars, set), nil }))
}

func withUnknownValues(ctx context.Context) context.Context {
	return context.WithValue(ctx, valuesKey{}, appValues(func() ([]string, error) { return nil, errUnknownValues }))
}

func valuesOf(vars map[string]string, set appSecretSet) []string {
	var out []string
	add := func(v string) {
		if v != "" {
			out = append(out, v)
		}
	}
	for _, v := range vars {
		add(v)
	}
	for _, c := range set.Config {
		add(c["value"])
	}
	return out
}

func hidden(ctx context.Context, err error) error { return refusal(ctx, err, false) }

func shown(ctx context.Context, err error) error { return refusal(ctx, err, true) }

func refusal(ctx context.Context, err error, bodyWithoutNames bool) error {
	var se *arm.StatusError
	if !errors.As(err, &se) {
		return err
	}
	var values []string
	known := false
	if of, ok := ctx.Value(valuesKey{}).(appValues); ok {
		var verr error
		values, verr = of()
		known = verr == nil
	}
	if bodyWithoutNames && known && se.Code == "" && len(se.Fields) == 0 && !repeats(se.Body, values) {
		return err
	}
	said := se.StatusText
	if known && refusalName.MatchString(se.Code) && !repeats(se.Code, values) {
		said += ", code " + se.Code
	}
	var fields []string
	for _, f := range se.Fields {
		if known && refusalName.MatchString(f) && !repeats(f, values) {
			fields = append(fields, f)
		}
	}
	if len(fields) > 0 {
		said += ", refused fields " + strings.Join(fields, ", ")
	}
	return fmt.Errorf("%s %s: %s (the rest of Azure's answer is left out, because it may repeat the value of a secret)", se.Method, se.Path, said)
}

func repeats(text string, values []string) bool {
	for _, v := range values {
		quoted, _ := json.Marshal(v)
		if strings.Contains(text, v) || strings.Contains(text, string(quoted[1:len(quoted)-1])) {
			return true
		}
	}
	return false
}
