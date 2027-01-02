package dashback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbelle/shipelle/internal/dashpb"
)

type Actions interface {
	MayRead(caller *dashpb.Caller, app string) error
	Shown(caller *dashpb.Caller, snap *dashpb.Snapshot) (*dashpb.Snapshot, error)
	ShownSources(caller *dashpb.Caller, all *dashpb.DataSources) (*dashpb.DataSources, error)
	Act(ctx context.Context, caller *dashpb.Caller, app, action string, min, max int, confirm string) (string, error)
	Logs(ctx context.Context, caller *dashpb.Caller, app, since string) ([]*dashpb.LogLine, error)
	Load(ctx context.Context, caller *dashpb.Caller, app string) (*dashpb.Load, error)
}

type Settings interface {
	GetSettings(ctx context.Context, caller *dashpb.Caller) (*dashpb.Settings, error)
	SetUserSetting(ctx context.Context, caller *dashpb.Caller, agents string) (*dashpb.Settings, error)
	SetCompanySetting(ctx context.Context, caller *dashpb.Caller, def string, denyAll bool) (*dashpb.Settings, error)
	GetSecretAccess(ctx context.Context, caller *dashpb.Caller, scope string) (*dashpb.SecretAccess, error)
	SetSecretAccess(ctx context.Context, caller *dashpb.Caller, scope, def string, operatorOnly, all []string) (*dashpb.SecretAccess, error)
}

type Server struct {
	dashpb.UnimplementedDashboardServer
	C  *Collector
	A  Actions
	St Settings
}

var errNoSettings = status.Error(codes.Unavailable, "settings are not available")

func (s *Server) GetSettings(ctx context.Context, r *dashpb.GetSettingsRequest) (*dashpb.Settings, error) {
	if s.St == nil {
		return nil, errNoSettings
	}
	return s.St.GetSettings(ctx, r.GetCaller())
}

func (s *Server) SetUserSetting(ctx context.Context, r *dashpb.SetUserSettingRequest) (*dashpb.Settings, error) {
	if s.St == nil {
		return nil, errNoSettings
	}
	return s.St.SetUserSetting(ctx, r.GetCaller(), r.GetAgents())
}

func (s *Server) SetCompanySetting(ctx context.Context, r *dashpb.SetCompanySettingRequest) (*dashpb.Settings, error) {
	if s.St == nil {
		return nil, errNoSettings
	}
	return s.St.SetCompanySetting(ctx, r.GetCaller(), r.GetCompanyDefault(), r.GetDenyAll())
}

func (s *Server) GetSecretAccess(ctx context.Context, r *dashpb.GetSecretAccessRequest) (*dashpb.SecretAccess, error) {
	if s.St == nil {
		return nil, errNoSettings
	}
	return s.St.GetSecretAccess(ctx, r.GetCaller(), r.GetScope())
}

func (s *Server) SetSecretAccess(ctx context.Context, r *dashpb.SetSecretAccessRequest) (*dashpb.SecretAccess, error) {
	if s.St == nil {
		return nil, errNoSettings
	}
	return s.St.SetSecretAccess(ctx, r.GetCaller(), r.GetScope(), r.GetAccessDefault(), r.GetOperatorOnly(), r.GetAll())
}

var errNoApps = status.Error(codes.Unavailable, "the apps are not available")

func (s *Server) ListApps(_ context.Context, r *dashpb.ListAppsRequest) (*dashpb.Snapshot, error) {
	if s.A == nil {
		return nil, errNoApps
	}
	return s.A.Shown(r.GetCaller(), s.C.Snapshot())
}

func (s *Server) ListDataSources(_ context.Context, r *dashpb.ListDataSourcesRequest) (*dashpb.DataSources, error) {
	if s.A == nil {
		return nil, status.Error(codes.Unavailable, "the data sources are not available")
	}
	return s.A.ShownSources(r.GetCaller(), s.C.Sources())
}

func (s *Server) GetApp(_ context.Context, r *dashpb.GetAppRequest) (*dashpb.AppDetail, error) {
	if s.A == nil {
		return nil, errNoApps
	}
	if err := s.A.MayRead(r.GetCaller(), r.GetName()); err != nil {
		return nil, err
	}
	d, ok := s.C.Detail(r.GetName())
	if !ok {
		return nil, status.Errorf(codes.NotFound, "app %s is not in the dashboard's last collection", r.GetName())
	}
	return d, nil
}

func (s *Server) AppLogs(ctx context.Context, r *dashpb.AppLogsRequest) (*dashpb.Logs, error) {
	if s.A == nil {
		return nil, status.Error(codes.Unavailable, "logs are not available")
	}
	lines, err := s.A.Logs(ctx, r.GetCaller(), r.GetName(), r.GetSince())
	if err != nil {
		return nil, err
	}
	return &dashpb.Logs{Lines: lines}, nil
}

func (s *Server) AppLoad(ctx context.Context, r *dashpb.AppLoadRequest) (*dashpb.Load, error) {
	if s.A == nil {
		return nil, status.Error(codes.Unavailable, "the load is not available")
	}
	return s.A.Load(ctx, r.GetCaller(), r.GetName())
}

func (s *Server) Act(ctx context.Context, r *dashpb.ActRequest) (*dashpb.ActReply, error) {
	if s.A == nil {
		return nil, status.Error(codes.Unavailable, "actions are not available")
	}
	out, err := s.A.Act(ctx, r.GetCaller(), r.GetApp(), r.GetAction(), int(r.GetMin()), int(r.GetMax()), r.GetConfirm())
	if err != nil {
		return nil, err
	}
	s.C.Kick("action:" + r.GetAction())
	return &dashpb.ActReply{Outcome: out}, nil
}

func (s *Server) Refresh(ctx context.Context, r *dashpb.RefreshRequest) (*dashpb.RefreshReply, error) {
	reason := "refresh"
	if r.GetReason() != "" {
		reason = "refresh:" + r.GetReason()
	}
	id, started := s.C.Refresh(reason)
	return &dashpb.RefreshReply{CollectId: id, Started: started}, nil
}

func (s *Server) Watch(r *dashpb.WatchRequest, stream grpc.ServerStreamingServer[dashpb.Change]) error {
	ch, cancel := s.C.Subscribe()
	defer cancel()
	snap := s.C.Snapshot()
	var shown uint64
	if r.SinceVersion != nil {
		shown = snap.GetVersion()
	}
	if r.SinceVersion != nil && r.GetSinceVersion() != shown {
		resync := &dashpb.Change{Version: shown, CollectedUnixMs: snap.GetCollectedUnixMs(), Sandboxes: snap.GetSandboxes() != nil, Resync: true}
		for _, a := range snap.GetApps() {
			resync.Changed = append(resync.Changed, a.GetName())
		}
		if err := stream.Send(resync); err != nil {
			return err
		}
	}
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case c, ok := <-ch:
			if !ok {
				return status.Error(codes.ResourceExhausted, "the dashboard stream fell behind: reconnect")
			}
			if c.GetVersion() <= shown {
				c = &dashpb.Change{Version: shown, CollectedUnixMs: c.GetCollectedUnixMs()}
			}
			if err := stream.Send(c); err != nil {
				return err
			}
		}
	}
}

func CheckLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("backend address %q: %w", addr, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return errors.New("backend address " + addr + " is not a loopback address: the dashboard backend listens inside the container only")
}

func Listen(addr string) (net.Listener, error) {
	if err := CheckLoopback(addr); err != nil {
		return nil, err
	}
	return net.Listen("tcp", addr)
}

func NewGRPC(s *Server) *grpc.Server {
	g := grpc.NewServer()
	dashpb.RegisterDashboardServer(g, s)
	return g
}
