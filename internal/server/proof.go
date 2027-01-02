package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/orbelle/shipelle/internal/apps"
	"github.com/orbelle/shipelle/internal/arm"
)

const (
	proofKeyEntry = SettingVaultPrefix + "proof-key"
	proofType     = "shipelle-health-proof"
	proofLasts    = 24 * time.Hour
)

var guardedName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type healthProof struct {
	jwt.RegisteredClaims
	App      string `json:"app"`
	Digest   string `json:"digest"`
	Revision string `json:"revision"`
}

func (s *Server) makeProofKey(ctx context.Context) error {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	return s.Vault.Set(ctx, proofKeyEntry, base64.StdEncoding.EncodeToString(der))
}

func (s *Server) proofKey(ctx context.Context) (ed25519.PrivateKey, error) {
	writing, cancel := context.WithTimeout(ctx, s.waiting().proofWrite)
	defer cancel()
	value, updated, err := s.Vault.get(writing, proofKeyEntry)
	if errors.Is(err, ErrSecretNotFound) {
		if err := s.makeProofKey(writing); err != nil {
			return nil, err
		}
		s.Log.Info("proof.key.make", "env", s.Env)
		return s.settledProofKey(ctx)
	}
	if err != nil {
		return nil, err
	}
	if time.Since(time.Unix(updated, 0)) < s.waiting().proofSettle {
		return s.settledProofKey(ctx)
	}
	return readProofKey(value)
}

func (s *Server) settledProofKey(ctx context.Context) (ed25519.PrivateKey, error) {
	if err := pause(ctx, s.waiting().proofSettle); err != nil {
		return nil, err
	}
	value, err := s.Vault.Get(ctx, proofKeyEntry)
	if err != nil {
		return nil, err
	}
	return readProofKey(value)
}

func readProofKey(value string) (ed25519.PrivateKey, error) {
	der, err := base64.StdEncoding.DecodeString(value)
	if err == nil {
		var parsed any
		if parsed, err = x509.ParsePKCS8PrivateKey(der); err == nil {
			if key, ok := parsed.(ed25519.PrivateKey); ok {
				return key, nil
			}
		}
	}
	return nil, errors.New("the key that signs health proofs is unreadable in the vault: an admin replaces it with shipelle proof-key replace")
}

func publicProofKey(key ed25519.PrivateKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	return base64.StdEncoding.EncodeToString(der), err
}

func (s *Server) proofKeyAdmin(w http.ResponseWriter, action string, caller Caller) bool {
	if s.IsAdmin(caller.Name) {
		return true
	}
	why := caller.Name + " is not one"
	if len(s.Admins) == 0 {
		why = noAdmin
	}
	s.armFail(w, action, "", caller, &AuthError{Status: http.StatusForbidden, Reason: "the key that signs health proofs is for the admins of env " + s.Env + " only: " + why})
	return false
}

func (s *Server) answerProofKey(w http.ResponseWriter, action string, caller Caller, key ed25519.PrivateKey, err error) {
	public := ""
	if err == nil {
		public, err = publicProofKey(key)
	}
	if err != nil {
		s.armFail(w, action, "", caller, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"env": s.Env, "publicKey": public})
}

func (s *Server) showProofKey(w http.ResponseWriter, r *http.Request, caller Caller) {
	if !s.proofKeyAdmin(w, "proof.key.show", caller) {
		return
	}
	s.Log.Info("proof.key.show", "caller", caller.Name, "oid", caller.OID, "env", s.Env)
	key, err := s.proofKey(r.Context())
	s.answerProofKey(w, "proof.key.show", caller, key, err)
}

func (s *Server) replaceProofKey(w http.ResponseWriter, r *http.Request, caller Caller) {
	if !s.proofKeyAdmin(w, "proof.key.replace", caller) {
		return
	}
	writing, cancel := context.WithTimeout(r.Context(), s.waiting().proofWrite)
	defer cancel()
	if err := s.makeProofKey(writing); err != nil {
		s.armFail(w, "proof.key.replace", "", caller, err)
		return
	}
	s.audit("proof.key.replace", caller, "")
	key, err := s.settledProofKey(r.Context())
	s.answerProofKey(w, "proof.key.replace", caller, key, err)
}

func (a deployedApp) servingRevisions() []string {
	var out []string
	if in := a.Properties.Configuration.Ingress; in != nil {
		for _, t := range in.Traffic {
			name := t.RevisionName
			if name == "" {
				name = a.Properties.LatestReadyRevisionName
			}
			if t.Weight > 0 && name != "" {
				out = append(out, name)
			}
		}
	}
	if len(out) == 0 && a.Properties.LatestReadyRevisionName != "" {
		out = append(out, a.Properties.LatestReadyRevisionName)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (s *Server) healthyDigest(ctx context.Context, app, asked string) (revision, digest string, err error) {
	refuse := func(why string, args ...any) (string, string, error) {
		return "", "", &protectedError{msg: "no health proof for " + app + ": " + fmt.Sprintf(why, args...)}
	}
	var live deployedApp
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, &live); err != nil {
		if errors.Is(err, arm.ErrNotFound) && s.sandboxRefused(ctx, "prove", app) != nil {
			return refuse("it runs as a sandbox, and Azure does not say whether the program in one is healthy")
		}
		return "", "", err
	}
	if by := apps.Protection(app, live.Tags, s.Self); by != "" {
		return "", "", protectedRefusal("prove the health of", app, by)
	}
	if state := live.Properties.RunningStatus; strings.EqualFold(state, "Stopped") || strings.EqualFold(state, "Stopping") {
		return refuse("it is stopped")
	}
	serving := live.servingRevisions()
	switch len(serving) {
	case 0:
		return refuse("no revision of it serves")
	case 1:
	default:
		return refuse("its traffic is divided between %s: try again when one release has all of it", strings.Join(serving, " and "))
	}
	var rev revisionRow
	if err := s.ARM.Get(ctx, appPath(app)+"/revisions/"+serving[0], appsAPI, &rev); err != nil {
		return "", "", fmt.Errorf("reading the serving revision %s: %v", serving[0], err)
	}
	if !strings.EqualFold(rev.Properties.HealthState, "Healthy") || rev.unhealthy() {
		return refuse("its serving revision %s is not healthy (health %s, state %s)", serving[0], firstOf(rev.Properties.HealthState), firstOf(rev.Properties.RunningState))
	}
	if list := rev.Properties.Template.Containers; len(list) > 0 {
		_, digest = apps.TagAndDigest(list[0].Image)
	}
	switch {
	case !manifestDigest.MatchString(digest):
		return refuse("its serving revision %s runs its image by tag, and a tag can move to another image: run shipelle releases -a %s, and then shipelle releases rollback <version> -a %s with the version that serves, which runs the same release by its digest", serving[0], app, app)
	case asked != "" && asked != digest:
		return refuse("its serving revision %s runs %s, not %s", serving[0], digest, asked)
	}
	return serving[0], digest, nil
}

func (s *Server) prove(w http.ResponseWriter, r *http.Request, caller Caller) {
	app := r.PathValue("app")
	var body struct {
		For    string `json:"for"`
		Digest string `json:"digest"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !guardedName.MatchString(body.For) || body.Digest != "" && !manifestDigest.MatchString(body.Digest) {
		fail(w, http.StatusBadRequest, "body must be {\"for\": \"<guarded environment>\", \"digest\": \"sha256:<64 hexadecimal digits>\"}, and the digest may be left out")
		return
	}
	if body.For == s.Env {
		fail(w, http.StatusBadRequest, "a health proof is for the guarded environment after "+s.Env+", not for "+s.Env+" itself")
		return
	}
	made := s.now().UTC().Truncate(time.Second)
	revision, digest, err := s.healthyDigest(r.Context(), app, body.Digest)
	if err != nil {
		s.armFail(w, "app.prove", app, caller, err)
		return
	}
	key, err := s.proofKey(r.Context())
	if err != nil {
		s.armFail(w, "app.prove", app, caller, err)
		return
	}
	ends := made.Add(proofLasts)
	claims := healthProof{App: app, Digest: digest, Revision: revision, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: s.Env, Audience: jwt.ClaimStrings{body.For}, IssuedAt: jwt.NewNumericDate(made), ExpiresAt: jwt.NewNumericDate(ends),
	}}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	token.Header["typ"] = proofType
	proof, err := token.SignedString(key)
	if err != nil {
		s.armFail(w, "app.prove", app, caller, err)
		return
	}
	s.audit("app.prove", caller, app, "digest", digest, "revision", revision, "for", body.For, "ends", ends.Format(time.RFC3339))
	writeJSON(w, http.StatusOK, map[string]string{"env": s.Env, "for": body.For, "app": app, "digest": digest, "revision": revision, "made": made.Format(time.RFC3339), "ends": ends.Format(time.RFC3339), "proof": proof})
}
