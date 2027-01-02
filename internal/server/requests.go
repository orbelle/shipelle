package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/arm"
	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	requestEntry = "request-"
	maxDiffCells = 1 << 20
)

var requestID = regexp.MustCompile(`^([a-z0-9-]+)-[0-9a-f]{8}$`)

type askedDeploy struct {
	ID     string    `json:"id"`
	App    string    `json:"app"`
	Digest string    `json:"digest"`
	Image  string    `json:"image"`
	Config string    `json:"config"`
	By     string    `json:"by"`
	Token  string    `json:"token"`
	Made   time.Time `json:"made"`
	Proof  string    `json:"proof"`
}

type shownProof struct {
	Env      string    `json:"env"`
	Revision string    `json:"revision"`
	Made     time.Time `json:"made"`
	Ends     time.Time `json:"ends"`
}

type shownRequest struct {
	ID     string     `json:"id"`
	App    string     `json:"app"`
	Digest string     `json:"digest"`
	Image  string     `json:"image"`
	By     string     `json:"by"`
	Token  string     `json:"token,omitempty"`
	Made   time.Time  `json:"made"`
	Ends   time.Time  `json:"ends"`
	Config string     `json:"configSHA256"`
	Proof  shownProof `json:"proof"`
}

type configChanges struct {
	From  string   `json:"from"`
	Lines []string `json:"lines"`
}

func requestKey(app string) string {
	return SettingVaultPrefix + requestEntry + app
}

func configSum(config string) string {
	sum := sha256.Sum256([]byte(config))
	return hex.EncodeToString(sum[:])
}

func (q askedDeploy) shown(p healthProof) shownRequest {
	return shownRequest{ID: q.ID, App: q.App, Digest: q.Digest, Image: q.Image, By: q.By, Token: q.Token, Made: q.Made, Ends: p.ExpiresAt.UTC(), Config: configSum(q.Config),
		Proof: shownProof{Env: p.Issuer, Revision: p.Revision, Made: p.IssuedAt.UTC(), Ends: p.ExpiresAt.UTC()}}
}

func (s *Server) asked(caller Caller, app, config string) askedDeploy {
	return askedDeploy{App: app, Config: config, By: caller.entry(), Token: caller.TokenID, Made: s.now().UTC().Truncate(time.Second)}
}

func (s *Server) requestRecord(caller Caller, q askedDeploy, p healthProof) []any {
	out := []any{"caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", q.App, "by", q.By, "token", q.Token, "made", q.Made, "image", q.Image, "digest", q.Digest, "configSHA256", configSum(q.Config)}
	if p.IssuedAt != nil && p.ExpiresAt != nil {
		out = append(out, "proofEnv", p.Issuer, "proofRevision", p.Revision, "proofMade", p.IssuedAt.UTC(), "proofEnds", p.ExpiresAt.UTC())
	}
	return out
}

func (s *Server) requestDeploy(w http.ResponseWriter, r *http.Request, caller Caller, dr deployRequest, app, registry, repo string) {
	q := s.asked(caller, app, dr.config)
	q.Image, q.Proof = registry+"/"+repo+":"+dr.tag, dr.proof
	digest, err := s.imageDigest(r.Context(), registry, repo, dr.tag)
	if errors.Is(err, errImageAbsent) {
		s.refuseGuarded(w, caller, q, healthProof{}, "the image "+q.Image+" is not in the registry of env "+s.Env+": copy it there with its digest unchanged; no request is made")
		return
	}
	if err != nil {
		s.armFail(w, "app.request", app, caller, fmt.Errorf("finding the digest of %s: %w; no request is made", q.Image, err))
		return
	}
	q.Digest = digest
	p, err := s.checkProof(dr.proof, app, digest)
	if err != nil {
		s.refuseGuarded(w, caller, q, p, "env "+s.Env+" is guarded, and a deploy of "+app+" needs a valid proof from env "+s.Guard.Before+" that "+digest+" is healthy there: "+err.Error()+"; no request is made")
		return
	}
	id := make([]byte, 4)
	_, _ = rand.Read(id)
	q.ID = app + "-" + hex.EncodeToString(id)
	packed := pack(q)
	if !fitsEntry(packed) {
		s.refuseGuarded(w, caller, q, p, "the configuration of "+app+" is too large to keep with a request; no request is made")
		return
	}
	replaces, _, _ := s.openRequest(r.Context(), app)
	listed, err := s.storeListed(r.Context(), strings.TrimSuffix(SettingVaultPrefix, "--"), requestEntry+app, asJSONText(packed))
	if err != nil {
		s.armFail(w, "app.request", app, caller, fmt.Errorf("the request could not be kept: %w", err))
		return
	}
	s.Log.Info("app.request", append(s.requestRecord(caller, q, p), "request", q.ID, "replaces", replaces.ID, "listed", listed)...)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": app, "image": q.Image, "request": q.shown(p)})
}

func (s *Server) openRequest(ctx context.Context, app string) (askedDeploy, healthProof, error) {
	var packed []byte
	found, err := s.readSetting(ctx, requestKey(app), &packed)
	if err != nil || !found {
		return askedDeploy{}, healthProof{}, err
	}
	var q askedDeploy
	if err := unpack(packed, &q); err != nil {
		return askedDeploy{}, healthProof{}, errors.New(requestKey(app) + " is unreadable in the vault")
	}
	p, err := s.checkProof(q.Proof, app, q.Digest)
	if err != nil {
		return askedDeploy{}, healthProof{}, nil
	}
	return q, p, nil
}

func (s *Server) listRequests(w http.ResponseWriter, r *http.Request, caller Caller) {
	list := []shownRequest{}
	if s.Guard.On() {
		names, err := s.Vault.List(r.Context(), SettingVaultPrefix+requestEntry)
		if err != nil {
			s.armFail(w, "requests.list", "", caller, err)
			return
		}
		for _, name := range names {
			app := strings.TrimPrefix(name, SettingVaultPrefix+requestEntry)
			if caller.outside(app) {
				continue
			}
			q, p, err := s.openRequest(r.Context(), app)
			if err != nil {
				s.armFail(w, "requests.list", app, caller, err)
				return
			}
			if q.ID != "" {
				list = append(list, q.shown(p))
			}
		}
	}
	slices.SortFunc(list, func(a, b shownRequest) int { return cmp.Or(a.Made.Compare(b.Made), cmp.Compare(a.ID, b.ID)) })
	s.Log.Info("requests.list", "caller", caller.Name, "oid", caller.OID, "env", s.Env)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "guarded": s.Guard.On(), "requests": list})
}

func (s *Server) showRequest(w http.ResponseWriter, r *http.Request, caller Caller) {
	id := r.PathValue("request")
	app := ""
	if m := requestID.FindStringSubmatch(id); m != nil && secretname.CheckApp(m[1]) == nil {
		app = m[1]
	}
	if app != "" {
		if err := s.withinLimit(caller.entry(), target{about: aboutPathApp, app: app, open: true}); err != nil {
			s.armFail(w, "requests.show", app, caller, err)
			return
		}
	}
	var q askedDeploy
	var p healthProof
	var err error
	if app != "" && s.Guard.On() {
		q, p, err = s.openRequest(r.Context(), app)
	}
	if err != nil {
		s.armFail(w, "requests.show", app, caller, err)
		return
	}
	if q.ID == "" || q.ID != id {
		fail(w, http.StatusNotFound, "no open request "+id+" in env "+s.Env)
		return
	}
	changes, err := s.configChanges(r.Context(), q)
	if err != nil {
		s.armFail(w, "requests.show", app, caller, err)
		return
	}
	s.Log.Info("requests.show", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", app, "request", id)
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "request": q.shown(p), "changes": changes})
}

func (s *Server) configChanges(ctx context.Context, q askedDeploy) (configChanges, error) {
	from, old, err := s.servingConfig(ctx, q.App)
	if err != nil {
		return configChanges{}, err
	}
	set, err := s.appSecrets(ctx, q.App)
	if err != nil {
		return configChanges{}, err
	}
	hide := hideSecrets(set)
	return configChanges{From: from, Lines: changedLines(hide(old), hide(q.Config))}, nil
}

func (s *Server) servingConfig(ctx context.Context, app string) (release, config string, err error) {
	if err := s.ARM.Get(ctx, appPath(app), appsAPI, nil); errors.Is(err, arm.ErrNotFound) {
		return "", "", nil
	} else if err != nil {
		return "", "", err
	}
	list, err := s.listReleases(ctx, app)
	if err != nil {
		return "", "", err
	}
	i := slices.IndexFunc(list, func(r listedRelease) bool { return r.Serving })
	if i < 0 {
		return "", "", nil
	}
	kept, err := s.readConfigs(ctx, app)
	if err != nil {
		return "", "", err
	}
	j := slices.IndexFunc(kept, func(c keptConfig) bool { return c.Revision == list[i].Revision })
	if j < 0 {
		return "", "", nil
	}
	return fmt.Sprintf("v%d", list[i].Version), kept[j].Config, nil
}

func hideSecrets(set appSecretSet) func(string) string {
	type hidden struct{ value, as string }
	var all []hidden
	for _, c := range set.Config {
		if c["value"] == "" {
			continue
		}
		quoted := asJSONText(c["value"])
		as := "(the value of the secret " + c["name"] + ")"
		all = append(all, hidden{c["value"], as}, hidden{quoted[1 : len(quoted)-1], as})
	}
	slices.SortStableFunc(all, func(a, b hidden) int { return len(b.value) - len(a.value) })
	var pairs []string
	for _, h := range all {
		pairs = append(pairs, h.value, h.as)
	}
	return strings.NewReplacer(pairs...).Replace
}

func linesOf(text string) []string {
	if text = strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n"); text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func changedLines(before, after string) []string {
	a, b := linesOf(before), linesOf(after)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	same := make([][]int, len(a)+1)
	if len(a)*len(b) <= maxDiffCells {
		for i := range same {
			same[i] = make([]int, len(b)+1)
		}
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					same[i][j] = same[i+1][j+1] + 1
				} else {
					same[i][j] = max(same[i+1][j], same[i][j+1])
				}
			}
		}
	}
	out := []string{}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case same[0] != nil && i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case i < len(a) && (same[0] == nil || j == len(b) || same[i+1][j] >= same[i][j+1]):
			out = append(out, "- "+a[i])
			i++
		default:
			out = append(out, "+ "+b[j])
			j++
		}
	}
	return out
}
