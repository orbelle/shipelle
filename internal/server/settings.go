package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/orbelle/shipelle/internal/secretname"
)

const (
	SettingVaultPrefix = "shipellesetting--"
	AgentHeader        = "X-Shipelle-Agent"
	Allow              = "allow"
	Deny               = "deny"
	UseDefault         = "default"
	AccessAll          = "all"
	AccessOperator     = "operator"
)

var agentToolPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

func agentTool(header string) string {
	v := strings.ToLower(strings.TrimSpace(header))
	if v == "" {
		return ""
	}
	if !agentToolPattern.MatchString(v) {
		return "agent"
	}
	return v
}

type CompanySetting struct {
	Default   string `json:"default"`
	DenyAll   bool   `json:"deny_all"`
	UpdatedBy string `json:"updated_by,omitempty"`
	Updated   string `json:"updated,omitempty"`
}

type UserSetting struct {
	Email     string `json:"email,omitempty"`
	Agents    string `json:"agents"`
	UpdatedBy string `json:"updated_by,omitempty"`
	Updated   string `json:"updated,omitempty"`
}

type ScopeAccess struct {
	Default      string   `json:"default"`
	OperatorOnly []string `json:"operator_only"`
	UpdatedBy    string   `json:"updated_by,omitempty"`
	Updated      string   `json:"updated,omitempty"`
}

func (a ScopeAccess) OperatorOnlyKey(name string) bool {
	return a.Default == AccessOperator || slices.Contains(a.OperatorOnly, name)
}

func userKey(id string) string {
	sum := sha256.Sum256([]byte(id))
	return SettingVaultPrefix + "user-" + hex.EncodeToString(sum[:])[:32]
}

func scopeKey(scope string) string {
	return SettingVaultPrefix + "scope-" + scope
}

func (s *Server) readSetting(ctx context.Context, name string, into any) (bool, error) {
	val, err := s.Vault.Get(ctx, name)
	if errors.Is(err, ErrSecretNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(val), into); err != nil {
		return false, errors.New(name + " is unreadable in the vault")
	}
	return true, nil
}

func (s *Server) writeSetting(ctx context.Context, name string, v any) error {
	b, _ := json.Marshal(v)
	return s.Vault.Set(ctx, name, string(b))
}

func (s *Server) companySetting(ctx context.Context) (CompanySetting, error) {
	c := CompanySetting{Default: Allow}
	if _, err := s.readSetting(ctx, SettingVaultPrefix+"company", &c); err != nil {
		return CompanySetting{Default: Allow}, err
	}
	if c.Default != Deny {
		c.Default = Allow
	}
	return c, nil
}

func (s *Server) userSetting(ctx context.Context, id string) (UserSetting, error) {
	u := UserSetting{Agents: UseDefault}
	if id == "" {
		return u, nil
	}
	if _, err := s.readSetting(ctx, userKey(id), &u); err != nil {
		return UserSetting{Agents: UseDefault}, err
	}
	if u.Agents != Allow && u.Agents != Deny {
		u.Agents = UseDefault
	}
	return u, nil
}

func (s *Server) scopeAccess(ctx context.Context, scope string) (ScopeAccess, error) {
	a := ScopeAccess{Default: AccessAll, OperatorOnly: []string{}}
	if _, err := s.readSetting(ctx, scopeKey(scope), &a); err != nil {
		return ScopeAccess{Default: AccessAll, OperatorOnly: []string{}}, err
	}
	if a.Default != AccessOperator {
		a.Default = AccessAll
	}
	if a.OperatorOnly == nil {
		a.OperatorOnly = []string{}
	}
	return a, nil
}

func (s *Server) IsAdmin(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, a := range s.Admins {
		if email != "" && strings.ToLower(strings.TrimSpace(a)) == email {
			return true
		}
	}
	return false
}

type Effective struct {
	Agents string
	By     string
}

func (s *Server) effective(ctx context.Context, caller Caller) (Effective, CompanySetting, UserSetting, error) {
	c, err := s.companySetting(ctx)
	if err != nil {
		return Effective{}, c, UserSetting{}, err
	}
	u, err := s.userSetting(ctx, caller.OID)
	if err != nil {
		return Effective{}, c, u, err
	}
	switch {
	case c.DenyAll:
		return Effective{Deny, "the company setting (deny for every user)"}, c, u, nil
	case u.Agents == Allow || u.Agents == Deny:
		return Effective{u.Agents, "your setting"}, c, u, nil
	default:
		return Effective{c.Default, "the company default"}, c, u, nil
	}
}

func (s *Server) agentSecretsPolicy(ctx context.Context, caller Caller) error {
	if caller.Agent == "" {
		return nil
	}
	eff, _, _, err := s.effective(ctx, caller)
	if err != nil {
		return &AuthError{Status: http.StatusBadGateway, Reason: "reading the agent settings: " + err.Error()}
	}
	if eff.Agents == Deny {
		return &AuthError{Status: http.StatusForbidden, Reason: eff.By + " denies agents secret values (agent " + caller.Agent + "): a person changes it on the dashboard's Settings page"}
	}
	return nil
}

func operatorOnlyRefusal(scope, name, agent string) *AuthError {
	return &AuthError{Status: http.StatusForbidden, Reason: "secret " + name + " of " + scope + " is operator only: an agent (" + agent + ") never reads its value; a person can"}
}

func (s *Server) changeUserSetting(ctx context.Context, caller Caller, value string) (UserSetting, error) {
	if value != Allow && value != Deny && value != UseDefault {
		return UserSetting{}, &AuthError{Status: http.StatusBadRequest, Reason: "the setting is allow, deny or default"}
	}
	if caller.OID == "" {
		return UserSetting{}, &AuthError{Status: http.StatusBadRequest, Reason: "the caller has no user id"}
	}
	old, err := s.userSetting(ctx, caller.OID)
	if err != nil {
		return old, err
	}
	u := UserSetting{Email: caller.Name, Agents: value, UpdatedBy: caller.Name, Updated: s.now().UTC().Format(time.RFC3339)}
	if err := s.writeSetting(ctx, userKey(caller.OID), u); err != nil {
		return old, err
	}
	s.audit("settings.change", caller, "", "setting", "user.agents", "from", old.Agents, "to", value)
	return u, nil
}

func (s *Server) changeCompanySetting(ctx context.Context, caller Caller, def string, denyAll *bool) (CompanySetting, error) {
	old, err := s.companySetting(ctx)
	if err != nil {
		return old, err
	}
	if !s.IsAdmin(caller.Name) {
		return old, &AuthError{Status: http.StatusForbidden, Reason: "only an admin changes the company setting; " + caller.Name + " is not one (the admins are the people with the level admin in the shipelle server's SHIPELLE_SERVER_DEPLOYERS or, when that is unset, its SHIPELLE_SERVER_ADMINS or its own secret admins)"}
	}
	c := old
	if def != "" {
		if def != Allow && def != Deny {
			return old, &AuthError{Status: http.StatusBadRequest, Reason: "the company default is allow or deny"}
		}
		c.Default = def
	}
	if denyAll != nil {
		c.DenyAll = *denyAll
	}
	c.UpdatedBy, c.Updated = caller.Name, s.now().UTC().Format(time.RFC3339)
	if err := s.writeSetting(ctx, SettingVaultPrefix+"company", c); err != nil {
		return old, err
	}
	s.audit("settings.change", caller, "", "setting", "company", "from_default", old.Default, "to_default", c.Default, "from_deny_all", old.DenyAll, "to_deny_all", c.DenyAll)
	return c, nil
}

type AccessChange struct {
	Default      string   `json:"default"`
	OperatorOnly []string `json:"operator_only"`
	All          []string `json:"all"`
}

func (s *Server) changeAccess(ctx context.Context, caller Caller, scope string, ch AccessChange) (ScopeAccess, error) {
	if ch.Default != "" && ch.Default != AccessAll && ch.Default != AccessOperator {
		return ScopeAccess{}, &AuthError{Status: http.StatusBadRequest, Reason: "the default is all or operator"}
	}
	for _, n := range append(append([]string{}, ch.OperatorOnly...), ch.All...) {
		if secretname.CheckSecret(n) != nil {
			return ScopeAccess{}, &AuthError{Status: http.StatusBadRequest, Reason: n + ": " + secretname.ErrSecret.Error()}
		}
	}
	loosens := ch.Default == AccessAll || len(ch.All) > 0
	if loosens && (caller.Agent != "" || caller.TokenID != "") {
		who := "an agent (" + caller.Agent + ")"
		if caller.TokenID != "" {
			who = "an app token"
		}
		return ScopeAccess{}, &AuthError{Status: http.StatusForbidden, Reason: who + " may mark secrets operator only but never open them to agents again: a person does that"}
	}
	old, err := s.scopeAccess(ctx, scope)
	if err != nil {
		return old, err
	}
	a := ScopeAccess{Default: old.Default, OperatorOnly: append([]string{}, old.OperatorOnly...)}
	if ch.Default != "" {
		a.Default = ch.Default
	}
	for _, n := range ch.OperatorOnly {
		if !slices.Contains(a.OperatorOnly, n) {
			a.OperatorOnly = append(a.OperatorOnly, n)
		}
	}
	a.OperatorOnly = slices.DeleteFunc(a.OperatorOnly, func(n string) bool { return slices.Contains(ch.All, n) })
	sort.Strings(a.OperatorOnly)
	a.UpdatedBy, a.Updated = caller.Name, s.now().UTC().Format(time.RFC3339)
	if err := s.writeSetting(ctx, scopeKey(scope), a); err != nil {
		return old, err
	}
	s.audit("secrets.access", caller, scope, "agent", caller.Agent, "from_default", old.Default, "to_default", a.Default, "operator_only", ch.OperatorOnly, "all", ch.All)
	return a, nil
}

func (s *Server) dropAccessMark(ctx context.Context, scope, name string) {
	a, err := s.scopeAccess(ctx, scope)
	if err != nil || !slices.Contains(a.OperatorOnly, name) {
		return
	}
	a.OperatorOnly = slices.DeleteFunc(a.OperatorOnly, func(n string) bool { return n == name })
	if err := s.writeSetting(ctx, scopeKey(scope), a); err != nil {
		s.Log.Error("secrets.access", "app", scope, "name", name, "error", err.Error())
	}
}

func (s *Server) dropScopeAccess(ctx context.Context, scope string) {
	if s.Vault.URL == "" {
		return
	}
	if err := s.Vault.Delete(ctx, scopeKey(scope)); err != nil && !errors.Is(err, ErrSecretNotFound) {
		s.Log.Error("secrets.access", "app", scope, "error", err.Error())
	}
}

func writeAuthError(w http.ResponseWriter, err error) {
	var ae *AuthError
	if errors.As(err, &ae) {
		fail(w, ae.Status, ae.Reason)
		return
	}
	fail(w, http.StatusBadGateway, err.Error())
}

func (s *Server) getAccess(w http.ResponseWriter, r *http.Request, caller Caller) {
	scope := secretScope(r)
	a, err := s.scopeAccess(r.Context(), scope)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": scope, "default": a.Default, "operator_only": a.OperatorOnly, "updated_by": a.UpdatedBy, "updated": a.Updated})
}

func (s *Server) putAccess(w http.ResponseWriter, r *http.Request, caller Caller) {
	scope := secretScope(r)
	var ch AccessChange
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := json.NewDecoder(r.Body).Decode(&ch); err != nil {
		fail(w, http.StatusBadRequest, "body must be JSON {\"default\": \"all|operator\", \"operator_only\": [...], \"all\": [...]}")
		return
	}
	a, err := s.changeAccess(r.Context(), caller, scope, ch)
	if err != nil {
		s.Log.Warn("secrets.access refused", "caller", caller.Name, "oid", caller.OID, "env", s.Env, "app", scope, "agent", caller.Agent, "reason", err.Error())
		writeAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"env": s.Env, "app": scope, "default": a.Default, "operator_only": a.OperatorOnly, "updated_by": a.UpdatedBy, "updated": a.Updated})
}

func (s *Server) settingsView(w http.ResponseWriter, r *http.Request, caller Caller) {
	eff, c, u, err := s.effective(r.Context(), caller)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"env":       s.Env,
		"caller":    caller.Name,
		"agent":     caller.Agent,
		"effective": map[string]string{"agents": eff.Agents, "by": eff.By},
		"user":      u,
		"company":   c,
		"admin":     s.IsAdmin(caller.Name),
		"admins":    len(s.Admins),
	})
}
