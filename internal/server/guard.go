package server

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/appconfig"
)

const (
	EnvBeforeSetting    = "SHIPELLE_SERVER_ENV_BEFORE"
	EnvBeforeKeySetting = "SHIPELLE_SERVER_ENV_BEFORE_KEY"
	guardedCode         = "guarded"
)

type Guard struct {
	Before string
	Key    ed25519.PublicKey
}

func (g Guard) On() bool { return g.Before != "" || g.Key != nil }

func parseGuard(getenv func(string) string, env string) (Guard, error) {
	var g Guard
	if raw := getenv(EnvBeforeSetting); raw != "" {
		g.Before = strings.TrimSpace(raw)
		if !guardedName.MatchString(g.Before) {
			return Guard{}, errors.New(EnvBeforeSetting + " is not the name of an environment: give up to 64 letters, digits and . _ -")
		}
		if g.Before == env {
			return Guard{}, fmt.Errorf("%s names %s, which is this environment itself: give the name of the one before it", EnvBeforeSetting, env)
		}
	}
	if raw := getenv(EnvBeforeKeySetting); raw != "" {
		der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
		var parsed any
		if err == nil {
			parsed, err = x509.ParsePKIXPublicKey(der)
		}
		key, ok := parsed.(ed25519.PublicKey)
		if err != nil || !ok {
			return Guard{}, errors.New(EnvBeforeKeySetting + " is not a public key of health proofs: give the line that shipelle proof-key prints in the environment before this one")
		}
		g.Key = key
	}
	return g, nil
}

func (s *Server) GuardLacks() []string {
	var out []string
	if s.Guard.Before == "" {
		out = append(out, EnvBeforeSetting)
	}
	if s.Guard.Key == nil {
		out = append(out, EnvBeforeKeySetting)
	}
	if s.People == nil {
		out = append(out, PeopleSetting)
	}
	return out
}

func (s *Server) guardClosed() string {
	lacks := s.GuardLacks()
	if len(lacks) == 0 {
		return ""
	}
	return "env " + s.Env + " is guarded, and it takes no deploy of an app while its server lacks " + strings.Join(lacks, " and ") + ": an operator sets that in Azure; nothing is changed"
}

func (s *Server) checkProof(raw, app, digest string) (healthProof, error) {
	if raw == "" {
		return healthProof{}, errors.New("there is none, and shipelle deploy of this version of shipelle gets it by itself (shipelle update)")
	}
	var p healthProof
	parser := jwt.NewParser(jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}), jwt.WithStrictDecoding(), jwt.WithoutClaimsValidation())
	token, err := parser.ParseWithClaims(raw, &p, func(*jwt.Token) (any, error) { return s.Guard.Key, nil })
	switch {
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return healthProof{}, errors.New("it was changed, or signed by another key than that of " + EnvBeforeKeySetting)
	case err != nil:
		return healthProof{}, errors.New("it cannot be read, so it was changed or is no health proof")
	case token.Header["typ"] != proofType || p.IssuedAt == nil || p.ExpiresAt == nil:
		return healthProof{}, errors.New("it is no health proof")
	case p.Issuer != s.Guard.Before:
		return p, errors.New("it is from env " + p.Issuer + ", not from env " + s.Guard.Before)
	case !slices.Equal(p.Audience, []string{s.Env}):
		return p, errors.New("it is for env " + strings.Join(p.Audience, ", ") + ", not for env " + s.Env)
	case p.App != app:
		return p, errors.New("it is for app " + p.App + ", not for " + app)
	case p.Digest != digest:
		return p, errors.New("it is for " + p.Digest + ", not for " + digest)
	case !s.now().Before(p.ExpiresAt.Time):
		return p, errors.New("it ended at " + p.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return p, nil
}

func (s *Server) refuseGuarded(w http.ResponseWriter, caller Caller, q askedDeploy, p healthProof, why string) {
	s.Log.Warn("app.request refused", append(s.requestRecord(caller, q, p), "reason", why)...)
	writeJSON(w, http.StatusConflict, map[string]string{"error": why, "code": guardedCode, "before": s.Guard.Before, "digest": q.Digest})
}

func (s *Server) wasHealthyHere(ctx context.Context, app string, release storedRelease, config, goesOn string) error {
	refuse := func(why string) error {
		return &protectedError{msg: fmt.Sprintf("env %s is guarded, and puts back only a release that was healthy in it: %s; shipelle deploy asks for a deploy of its image; nothing is changed", s.Env, why)}
	}
	which := fmt.Sprintf("v%d of %s", release.Version, app)
	if !manifestDigest.MatchString(release.Digest) {
		return refuse("the server has no record of the digest of " + which)
	}
	if goesOn != "" {
		var stored []storedRelease
		if _, err := s.readSetting(ctx, releasesKey(app), &stored); err != nil {
			return err
		}
		if !slices.ContainsFunc(stored, func(r storedRelease) bool { return r.Revision == goesOn && r.Digest == release.Digest }) {
			return refuse("the server has no record that " + goesOn + " runs the image of " + which)
		}
	}
	cfg, err := appconfig.Parse(config, s.Env)
	if err != nil {
		return refuse("the configuration of " + which + " is not valid: " + err.Error())
	}
	if cfg.IsSandbox() {
		if release.State != releaseComplete {
			return refuse("the sandbox of " + which + " did not come up")
		}
		return nil
	}
	revs, err := s.revisions(ctx, app)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(revs, func(r revisionRow) bool { return r.Name == release.Revision })
	switch {
	case i < 0:
		return refuse("Azure no longer has the revision " + release.Revision + " of " + which)
	case !strings.EqualFold(revs[i].Properties.HealthState, "Healthy") || revs[i].unhealthy():
		return refuse("the revision " + release.Revision + " of " + which + " is not healthy (health " + firstOf(revs[i].Properties.HealthState) + ")")
	}
	return nil
}
