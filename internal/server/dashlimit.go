package server

import (
	"maps"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/dashpb"
	"github.com/orbelle/shipelle/internal/sandboxes"
	"github.com/orbelle/shipelle/internal/secretname"
)

func (d DashActions) within(c *dashpb.Caller, action string, t target) error {
	if c.GetName() == "" {
		return status.Error(codes.Unauthenticated, "the call does not say who asks")
	}
	err := d.S.withinLimit(c.GetName(), t)
	if err == nil {
		return nil
	}
	d.S.Log.Warn("denied", "caller", c.GetName(), "oid", c.GetOid(), "env", d.S.Env, "app", t.app, "action", action, "status", http.StatusForbidden, "reason", err.Error(), "via", "dashboard")
	return grpcError(err)
}

func (d DashActions) MayRead(c *dashpb.Caller, app string) error {
	return d.within(c, "app.status", target{about: aboutPathApp, app: app, open: true})
}

func scopeTarget(scope string, open bool) target {
	if scope == secretname.Global {
		return target{about: aboutEnv, open: open}
	}
	return target{about: aboutPathApp, app: scope, open: open}
}

func outsideAppPB(a *dashpb.App) *dashpb.App {
	return &dashpb.App{Name: a.GetName(), Replicas: a.GetReplicas(), Status: a.GetStatus(), Health: a.GetHealth(), Provisioning: a.GetProvisioning(), RevisionState: a.GetRevisionState(), Protected: a.GetProtected(), Tags: a.GetTags()}
}

func outsideSandboxPB(b *dashpb.Sandbox) *dashpb.Sandbox {
	labels := maps.Clone(b.GetLabels())
	delete(labels, sandboxes.RevisionLabel)
	out := &dashpb.Sandbox{App: b.GetApp(), Labels: labels, Cpu: b.GetCpu(), Memory: b.GetMemory(), Disk: b.GetDisk(), State: b.GetState(), CreatedUnixMs: b.GetCreatedUnixMs()}
	if b.GetApp() == "" {
		out.Id, out.Group = b.GetId(), b.GetGroup()
	}
	return out
}

func (d DashActions) Shown(c *dashpb.Caller, snap *dashpb.Snapshot) (*dashpb.Snapshot, error) {
	if err := d.within(c, "apps.list", target{about: aboutEnv, open: true}); err != nil {
		return nil, err
	}
	caller := Caller{Apps: d.S.limitOf(c.GetName())}
	if caller.Apps == nil {
		return snap, nil
	}
	out := &dashpb.Snapshot{CollectedUnixMs: snap.GetCollectedUnixMs(), Version: snap.GetVersion(), Error: snap.GetError()}
	for _, a := range snap.GetApps() {
		if caller.outside(a.GetName()) {
			a = outsideAppPB(a)
		}
		out.Apps = append(out.Apps, a)
	}
	if boxes := snap.GetSandboxes(); boxes != nil {
		out.Sandboxes = &dashpb.Sandboxes{Unread: boxes.GetUnread(), Pending: boxes.GetPending()}
		for _, b := range boxes.GetList() {
			if caller.outside(b.GetApp()) {
				if b.GetSuperseded() {
					continue
				}
				b = outsideSandboxPB(b)
			}
			out.Sandboxes.List = append(out.Sandboxes.List, b)
		}
	}
	return out, nil
}
