package server

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/secretname"
)

func grpcError(err error) error {
	var ae *AuthError
	if errors.As(err, &ae) {
		switch ae.Status {
		case http.StatusForbidden:
			return status.Error(codes.PermissionDenied, ae.Reason)
		case http.StatusBadRequest:
			return status.Error(codes.InvalidArgument, ae.Reason)
		}
		return status.Error(codes.Unavailable, ae.Reason)
	}
	return status.Error(codes.Unavailable, err.Error())
}

func (d DashActions) settingsPB(ctx context.Context, caller Caller) (*dashpb.Settings, error) {
	s := d.S
	eff, c, u, err := s.effective(ctx, caller)
	if err != nil {
		return nil, grpcError(err)
	}
	agents := u.Agents
	if agents == "" {
		agents = UseDefault
	}
	return &dashpb.Settings{
		Effective: eff.Agents, EffectiveBy: eff.By, UserAgents: agents, UserUpdated: u.Updated,
		CompanyDefault: c.Default, CompanyDenyAll: c.DenyAll, CompanyUpdatedBy: c.UpdatedBy, CompanyUpdated: c.Updated,
		Admin: s.IsAdmin(caller.Name), Admins: int32(len(s.Admins)),
	}, nil
}

func (d DashActions) GetSettings(ctx context.Context, c *dashpb.Caller) (*dashpb.Settings, error) {
	if err := d.within(c, "settings.view", target{about: aboutNoApp}); err != nil {
		return nil, err
	}
	return d.settingsPB(ctx, callerFrom(c))
}

func (d DashActions) SetUserSetting(ctx context.Context, c *dashpb.Caller, agents string) (*dashpb.Settings, error) {
	about := target{about: aboutNoApp}
	if err := d.within(c, "settings.change", about); err != nil {
		return nil, err
	}
	caller := callerFrom(c)
	err := d.S.allow(caller.Name, Deployer, about)
	if err == nil {
		_, err = d.S.changeUserSetting(ctx, caller, agents)
	}
	if err != nil {
		d.S.Log.Warn("settings.change refused", "caller", caller.Name, "oid", caller.OID, "env", d.S.Env, "setting", "user.agents", "reason", err.Error(), "via", "dashboard")
		return nil, grpcError(err)
	}
	return d.settingsPB(ctx, caller)
}

func (d DashActions) SetCompanySetting(ctx context.Context, c *dashpb.Caller, def string, denyAll bool) (*dashpb.Settings, error) {
	if err := d.within(c, "settings.change", target{about: aboutEnv}); err != nil {
		return nil, err
	}
	caller := callerFrom(c)
	if _, err := d.S.changeCompanySetting(ctx, caller, def, &denyAll); err != nil {
		d.S.Log.Warn("settings.change refused", "caller", caller.Name, "oid", caller.OID, "env", d.S.Env, "setting", "company", "reason", err.Error(), "via", "dashboard")
		return nil, grpcError(err)
	}
	return d.settingsPB(ctx, caller)
}

func checkScope(scope string) error {
	if scope == secretname.Global {
		return nil
	}
	if err := secretname.CheckApp(scope); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	return nil
}

func (d DashActions) accessPB(ctx context.Context, scope string, a ScopeAccess) (*dashpb.SecretAccess, error) {
	names := []string{}
	if d.S.Vault.URL != "" {
		full, err := d.S.Vault.List(ctx, scope+"--")
		if err != nil {
			return nil, status.Error(codes.Unavailable, "Could not list the secrets: "+err.Error())
		}
		for _, f := range full {
			names = append(names, strings.TrimPrefix(f, scope+"--"))
		}
		sort.Strings(names)
	}
	return &dashpb.SecretAccess{Scope: scope, AccessDefault: a.Default, OperatorOnly: a.OperatorOnly, Names: names, UpdatedBy: a.UpdatedBy, Updated: a.Updated}, nil
}

func (d DashActions) GetSecretAccess(ctx context.Context, c *dashpb.Caller, scope string) (*dashpb.SecretAccess, error) {
	if err := checkScope(scope); err != nil {
		return nil, err
	}
	if err := d.within(c, "secrets.access.view", scopeTarget(scope, true)); err != nil {
		return nil, err
	}
	if err := d.S.maySecretsOf(callerFrom(c), scope); err != nil {
		return nil, grpcError(err)
	}
	a, err := d.S.scopeAccess(ctx, scope)
	if err != nil {
		return nil, grpcError(err)
	}
	return d.accessPB(ctx, scope, a)
}

func (d DashActions) SetSecretAccess(ctx context.Context, c *dashpb.Caller, scope, def string, operatorOnly, all []string) (*dashpb.SecretAccess, error) {
	if err := checkScope(scope); err != nil {
		return nil, err
	}
	about := scopeTarget(scope, scope != secretname.Global)
	if err := d.within(c, "secrets.access", about); err != nil {
		return nil, err
	}
	caller := callerFrom(c)
	var a ScopeAccess
	err := d.S.allow(caller.Name, Deployer, about)
	if err == nil {
		err = d.S.maySecretsOf(caller, scope)
	}
	if err == nil && scope != secretname.Global {
		if msg := d.S.sandboxRefusal(ctx, scope); msg != "" {
			return nil, status.Error(codes.FailedPrecondition, msg)
		}
	}
	if err == nil {
		a, err = d.S.changeAccess(ctx, caller, scope, AccessChange{Default: def, OperatorOnly: operatorOnly, All: all})
	}
	if err != nil {
		d.S.Log.Warn("secrets.access refused", "caller", caller.Name, "oid", caller.OID, "env", d.S.Env, "app", scope, "reason", err.Error(), "via", "dashboard")
		return nil, grpcError(err)
	}
	return d.accessPB(ctx, scope, a)
}
