package dashpb

import (
	context "context"
	grpc "google.golang.org/grpc"
	codes "google.golang.org/grpc/codes"
	status "google.golang.org/grpc/status"
)

const _ = grpc.SupportPackageIsVersion9

const (
	Dashboard_ListApps_FullMethodName          = "/shipelle.dashboard.v1.Dashboard/ListApps"
	Dashboard_GetApp_FullMethodName            = "/shipelle.dashboard.v1.Dashboard/GetApp"
	Dashboard_ListDataSources_FullMethodName   = "/shipelle.dashboard.v1.Dashboard/ListDataSources"
	Dashboard_AppLogs_FullMethodName           = "/shipelle.dashboard.v1.Dashboard/AppLogs"
	Dashboard_AppLoad_FullMethodName           = "/shipelle.dashboard.v1.Dashboard/AppLoad"
	Dashboard_Act_FullMethodName               = "/shipelle.dashboard.v1.Dashboard/Act"
	Dashboard_Refresh_FullMethodName           = "/shipelle.dashboard.v1.Dashboard/Refresh"
	Dashboard_Watch_FullMethodName             = "/shipelle.dashboard.v1.Dashboard/Watch"
	Dashboard_GetSettings_FullMethodName       = "/shipelle.dashboard.v1.Dashboard/GetSettings"
	Dashboard_SetUserSetting_FullMethodName    = "/shipelle.dashboard.v1.Dashboard/SetUserSetting"
	Dashboard_SetCompanySetting_FullMethodName = "/shipelle.dashboard.v1.Dashboard/SetCompanySetting"
	Dashboard_GetSecretAccess_FullMethodName   = "/shipelle.dashboard.v1.Dashboard/GetSecretAccess"
	Dashboard_SetSecretAccess_FullMethodName   = "/shipelle.dashboard.v1.Dashboard/SetSecretAccess"
)

type DashboardClient interface {
	ListApps(ctx context.Context, in *ListAppsRequest, opts ...grpc.CallOption) (*Snapshot, error)
	GetApp(ctx context.Context, in *GetAppRequest, opts ...grpc.CallOption) (*AppDetail, error)
	ListDataSources(ctx context.Context, in *ListDataSourcesRequest, opts ...grpc.CallOption) (*DataSources, error)
	AppLogs(ctx context.Context, in *AppLogsRequest, opts ...grpc.CallOption) (*Logs, error)
	AppLoad(ctx context.Context, in *AppLoadRequest, opts ...grpc.CallOption) (*Load, error)
	Act(ctx context.Context, in *ActRequest, opts ...grpc.CallOption) (*ActReply, error)
	Refresh(ctx context.Context, in *RefreshRequest, opts ...grpc.CallOption) (*RefreshReply, error)
	Watch(ctx context.Context, in *WatchRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[Change], error)
	GetSettings(ctx context.Context, in *GetSettingsRequest, opts ...grpc.CallOption) (*Settings, error)
	SetUserSetting(ctx context.Context, in *SetUserSettingRequest, opts ...grpc.CallOption) (*Settings, error)
	SetCompanySetting(ctx context.Context, in *SetCompanySettingRequest, opts ...grpc.CallOption) (*Settings, error)
	GetSecretAccess(ctx context.Context, in *GetSecretAccessRequest, opts ...grpc.CallOption) (*SecretAccess, error)
	SetSecretAccess(ctx context.Context, in *SetSecretAccessRequest, opts ...grpc.CallOption) (*SecretAccess, error)
}

type dashboardClient struct {
	cc grpc.ClientConnInterface
}

func NewDashboardClient(cc grpc.ClientConnInterface) DashboardClient {
	return &dashboardClient{cc}
}

func (c *dashboardClient) ListApps(ctx context.Context, in *ListAppsRequest, opts ...grpc.CallOption) (*Snapshot, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(Snapshot)
	err := c.cc.Invoke(ctx, Dashboard_ListApps_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) GetApp(ctx context.Context, in *GetAppRequest, opts ...grpc.CallOption) (*AppDetail, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(AppDetail)
	err := c.cc.Invoke(ctx, Dashboard_GetApp_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) ListDataSources(ctx context.Context, in *ListDataSourcesRequest, opts ...grpc.CallOption) (*DataSources, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(DataSources)
	err := c.cc.Invoke(ctx, Dashboard_ListDataSources_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) AppLogs(ctx context.Context, in *AppLogsRequest, opts ...grpc.CallOption) (*Logs, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(Logs)
	err := c.cc.Invoke(ctx, Dashboard_AppLogs_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) AppLoad(ctx context.Context, in *AppLoadRequest, opts ...grpc.CallOption) (*Load, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(Load)
	err := c.cc.Invoke(ctx, Dashboard_AppLoad_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) Act(ctx context.Context, in *ActRequest, opts ...grpc.CallOption) (*ActReply, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(ActReply)
	err := c.cc.Invoke(ctx, Dashboard_Act_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) Refresh(ctx context.Context, in *RefreshRequest, opts ...grpc.CallOption) (*RefreshReply, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(RefreshReply)
	err := c.cc.Invoke(ctx, Dashboard_Refresh_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) Watch(ctx context.Context, in *WatchRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[Change], error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	stream, err := c.cc.NewStream(ctx, &Dashboard_ServiceDesc.Streams[0], Dashboard_Watch_FullMethodName, cOpts...)
	if err != nil {
		return nil, err
	}
	x := &grpc.GenericClientStream[WatchRequest, Change]{ClientStream: stream}
	if err := x.ClientStream.SendMsg(in); err != nil {
		return nil, err
	}
	if err := x.ClientStream.CloseSend(); err != nil {
		return nil, err
	}
	return x, nil
}

type Dashboard_WatchClient = grpc.ServerStreamingClient[Change]

func (c *dashboardClient) GetSettings(ctx context.Context, in *GetSettingsRequest, opts ...grpc.CallOption) (*Settings, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(Settings)
	err := c.cc.Invoke(ctx, Dashboard_GetSettings_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) SetUserSetting(ctx context.Context, in *SetUserSettingRequest, opts ...grpc.CallOption) (*Settings, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(Settings)
	err := c.cc.Invoke(ctx, Dashboard_SetUserSetting_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) SetCompanySetting(ctx context.Context, in *SetCompanySettingRequest, opts ...grpc.CallOption) (*Settings, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(Settings)
	err := c.cc.Invoke(ctx, Dashboard_SetCompanySetting_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) GetSecretAccess(ctx context.Context, in *GetSecretAccessRequest, opts ...grpc.CallOption) (*SecretAccess, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(SecretAccess)
	err := c.cc.Invoke(ctx, Dashboard_GetSecretAccess_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *dashboardClient) SetSecretAccess(ctx context.Context, in *SetSecretAccessRequest, opts ...grpc.CallOption) (*SecretAccess, error) {
	cOpts := append([]grpc.CallOption{grpc.StaticMethod()}, opts...)
	out := new(SecretAccess)
	err := c.cc.Invoke(ctx, Dashboard_SetSecretAccess_FullMethodName, in, out, cOpts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type DashboardServer interface {
	ListApps(context.Context, *ListAppsRequest) (*Snapshot, error)
	GetApp(context.Context, *GetAppRequest) (*AppDetail, error)
	ListDataSources(context.Context, *ListDataSourcesRequest) (*DataSources, error)
	AppLogs(context.Context, *AppLogsRequest) (*Logs, error)
	AppLoad(context.Context, *AppLoadRequest) (*Load, error)
	Act(context.Context, *ActRequest) (*ActReply, error)
	Refresh(context.Context, *RefreshRequest) (*RefreshReply, error)
	Watch(*WatchRequest, grpc.ServerStreamingServer[Change]) error
	GetSettings(context.Context, *GetSettingsRequest) (*Settings, error)
	SetUserSetting(context.Context, *SetUserSettingRequest) (*Settings, error)
	SetCompanySetting(context.Context, *SetCompanySettingRequest) (*Settings, error)
	GetSecretAccess(context.Context, *GetSecretAccessRequest) (*SecretAccess, error)
	SetSecretAccess(context.Context, *SetSecretAccessRequest) (*SecretAccess, error)
	mustEmbedUnimplementedDashboardServer()
}

type UnimplementedDashboardServer struct{}

func (UnimplementedDashboardServer) ListApps(context.Context, *ListAppsRequest) (*Snapshot, error) {
	return nil, status.Error(codes.Unimplemented, "method ListApps not implemented")
}
func (UnimplementedDashboardServer) GetApp(context.Context, *GetAppRequest) (*AppDetail, error) {
	return nil, status.Error(codes.Unimplemented, "method GetApp not implemented")
}
func (UnimplementedDashboardServer) ListDataSources(context.Context, *ListDataSourcesRequest) (*DataSources, error) {
	return nil, status.Error(codes.Unimplemented, "method ListDataSources not implemented")
}
func (UnimplementedDashboardServer) AppLogs(context.Context, *AppLogsRequest) (*Logs, error) {
	return nil, status.Error(codes.Unimplemented, "method AppLogs not implemented")
}
func (UnimplementedDashboardServer) AppLoad(context.Context, *AppLoadRequest) (*Load, error) {
	return nil, status.Error(codes.Unimplemented, "method AppLoad not implemented")
}
func (UnimplementedDashboardServer) Act(context.Context, *ActRequest) (*ActReply, error) {
	return nil, status.Error(codes.Unimplemented, "method Act not implemented")
}
func (UnimplementedDashboardServer) Refresh(context.Context, *RefreshRequest) (*RefreshReply, error) {
	return nil, status.Error(codes.Unimplemented, "method Refresh not implemented")
}
func (UnimplementedDashboardServer) Watch(*WatchRequest, grpc.ServerStreamingServer[Change]) error {
	return status.Error(codes.Unimplemented, "method Watch not implemented")
}
func (UnimplementedDashboardServer) GetSettings(context.Context, *GetSettingsRequest) (*Settings, error) {
	return nil, status.Error(codes.Unimplemented, "method GetSettings not implemented")
}
func (UnimplementedDashboardServer) SetUserSetting(context.Context, *SetUserSettingRequest) (*Settings, error) {
	return nil, status.Error(codes.Unimplemented, "method SetUserSetting not implemented")
}
func (UnimplementedDashboardServer) SetCompanySetting(context.Context, *SetCompanySettingRequest) (*Settings, error) {
	return nil, status.Error(codes.Unimplemented, "method SetCompanySetting not implemented")
}
func (UnimplementedDashboardServer) GetSecretAccess(context.Context, *GetSecretAccessRequest) (*SecretAccess, error) {
	return nil, status.Error(codes.Unimplemented, "method GetSecretAccess not implemented")
}
func (UnimplementedDashboardServer) SetSecretAccess(context.Context, *SetSecretAccessRequest) (*SecretAccess, error) {
	return nil, status.Error(codes.Unimplemented, "method SetSecretAccess not implemented")
}
func (UnimplementedDashboardServer) mustEmbedUnimplementedDashboardServer() {}
func (UnimplementedDashboardServer) testEmbeddedByValue()                   {}

type UnsafeDashboardServer interface {
	mustEmbedUnimplementedDashboardServer()
}

func RegisterDashboardServer(s grpc.ServiceRegistrar, srv DashboardServer) {

	if t, ok := srv.(interface{ testEmbeddedByValue() }); ok {
		t.testEmbeddedByValue()
	}
	s.RegisterService(&Dashboard_ServiceDesc, srv)
}

func _Dashboard_ListApps_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(ListAppsRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).ListApps(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_ListApps_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).ListApps(ctx, req.(*ListAppsRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_GetApp_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetAppRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).GetApp(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_GetApp_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).GetApp(ctx, req.(*GetAppRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_ListDataSources_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(ListDataSourcesRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).ListDataSources(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_ListDataSources_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).ListDataSources(ctx, req.(*ListDataSourcesRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_AppLogs_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(AppLogsRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).AppLogs(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_AppLogs_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).AppLogs(ctx, req.(*AppLogsRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_AppLoad_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(AppLoadRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).AppLoad(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_AppLoad_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).AppLoad(ctx, req.(*AppLoadRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_Act_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(ActRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).Act(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_Act_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).Act(ctx, req.(*ActRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_Refresh_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(RefreshRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).Refresh(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_Refresh_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).Refresh(ctx, req.(*RefreshRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_Watch_Handler(srv interface{}, stream grpc.ServerStream) error {
	m := new(WatchRequest)
	if err := stream.RecvMsg(m); err != nil {
		return err
	}
	return srv.(DashboardServer).Watch(m, &grpc.GenericServerStream[WatchRequest, Change]{ServerStream: stream})
}

type Dashboard_WatchServer = grpc.ServerStreamingServer[Change]

func _Dashboard_GetSettings_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetSettingsRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).GetSettings(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_GetSettings_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).GetSettings(ctx, req.(*GetSettingsRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_SetUserSetting_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(SetUserSettingRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).SetUserSetting(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_SetUserSetting_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).SetUserSetting(ctx, req.(*SetUserSettingRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_SetCompanySetting_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(SetCompanySettingRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).SetCompanySetting(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_SetCompanySetting_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).SetCompanySetting(ctx, req.(*SetCompanySettingRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_GetSecretAccess_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetSecretAccessRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).GetSecretAccess(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_GetSecretAccess_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).GetSecretAccess(ctx, req.(*GetSecretAccessRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _Dashboard_SetSecretAccess_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(SetSecretAccessRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(DashboardServer).SetSecretAccess(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: Dashboard_SetSecretAccess_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(DashboardServer).SetSecretAccess(ctx, req.(*SetSecretAccessRequest))
	}
	return interceptor(ctx, in, info, handler)
}

var Dashboard_ServiceDesc = grpc.ServiceDesc{
	ServiceName: "shipelle.dashboard.v1.Dashboard",
	HandlerType: (*DashboardServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "ListApps",
			Handler:    _Dashboard_ListApps_Handler,
		},
		{
			MethodName: "GetApp",
			Handler:    _Dashboard_GetApp_Handler,
		},
		{
			MethodName: "ListDataSources",
			Handler:    _Dashboard_ListDataSources_Handler,
		},
		{
			MethodName: "AppLogs",
			Handler:    _Dashboard_AppLogs_Handler,
		},
		{
			MethodName: "AppLoad",
			Handler:    _Dashboard_AppLoad_Handler,
		},
		{
			MethodName: "Act",
			Handler:    _Dashboard_Act_Handler,
		},
		{
			MethodName: "Refresh",
			Handler:    _Dashboard_Refresh_Handler,
		},
		{
			MethodName: "GetSettings",
			Handler:    _Dashboard_GetSettings_Handler,
		},
		{
			MethodName: "SetUserSetting",
			Handler:    _Dashboard_SetUserSetting_Handler,
		},
		{
			MethodName: "SetCompanySetting",
			Handler:    _Dashboard_SetCompanySetting_Handler,
		},
		{
			MethodName: "GetSecretAccess",
			Handler:    _Dashboard_GetSecretAccess_Handler,
		},
		{
			MethodName: "SetSecretAccess",
			Handler:    _Dashboard_SetSecretAccess_Handler,
		},
	},
	Streams: []grpc.StreamDesc{
		{
			StreamName:    "Watch",
			Handler:       _Dashboard_Watch_Handler,
			ServerStreams: true,
		},
	},
	Metadata: "shipelle/dashboard/v1/dashboard.proto",
}
