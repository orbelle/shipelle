package dashpb

import (
	protoreflect "google.golang.org/protobuf/reflect/protoreflect"
	protoimpl "google.golang.org/protobuf/runtime/protoimpl"
	reflect "reflect"
	sync "sync"
	unsafe "unsafe"
)

const (
	_ = protoimpl.EnforceVersion(20 - protoimpl.MinVersion)

	_ = protoimpl.EnforceVersion(protoimpl.MaxVersion - 20)
)

type DataSourceKind int32

const (
	DataSourceKind_DATA_SOURCE_KIND_UNSPECIFIED DataSourceKind = 0
	DataSourceKind_DATA_SOURCE_KIND_POSTGRES    DataSourceKind = 1
	DataSourceKind_DATA_SOURCE_KIND_REDIS       DataSourceKind = 2
	DataSourceKind_DATA_SOURCE_KIND_BUCKET      DataSourceKind = 3
	DataSourceKind_DATA_SOURCE_KIND_DATA_SET    DataSourceKind = 4
)

var (
	DataSourceKind_name = map[int32]string{
		0: "DATA_SOURCE_KIND_UNSPECIFIED",
		1: "DATA_SOURCE_KIND_POSTGRES",
		2: "DATA_SOURCE_KIND_REDIS",
		3: "DATA_SOURCE_KIND_BUCKET",
		4: "DATA_SOURCE_KIND_DATA_SET",
	}
	DataSourceKind_value = map[string]int32{
		"DATA_SOURCE_KIND_UNSPECIFIED": 0,
		"DATA_SOURCE_KIND_POSTGRES":    1,
		"DATA_SOURCE_KIND_REDIS":       2,
		"DATA_SOURCE_KIND_BUCKET":      3,
		"DATA_SOURCE_KIND_DATA_SET":    4,
	}
)

func (x DataSourceKind) Enum() *DataSourceKind {
	p := new(DataSourceKind)
	*p = x
	return p
}

func (x DataSourceKind) String() string {
	return protoimpl.X.EnumStringOf(x.Descriptor(), protoreflect.EnumNumber(x))
}

func (DataSourceKind) Descriptor() protoreflect.EnumDescriptor {
	return file_shipelle_dashboard_v1_dashboard_proto_enumTypes[0].Descriptor()
}

func (DataSourceKind) Type() protoreflect.EnumType {
	return &file_shipelle_dashboard_v1_dashboard_proto_enumTypes[0]
}

func (x DataSourceKind) Number() protoreflect.EnumNumber {
	return protoreflect.EnumNumber(x)
}

func (DataSourceKind) EnumDescriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{0}
}

type Answer int32

const (
	Answer_ANSWER_UNSPECIFIED Answer = 0
	Answer_ANSWER_YES         Answer = 1
	Answer_ANSWER_NO          Answer = 2
)

var (
	Answer_name = map[int32]string{
		0: "ANSWER_UNSPECIFIED",
		1: "ANSWER_YES",
		2: "ANSWER_NO",
	}
	Answer_value = map[string]int32{
		"ANSWER_UNSPECIFIED": 0,
		"ANSWER_YES":         1,
		"ANSWER_NO":          2,
	}
)

func (x Answer) Enum() *Answer {
	p := new(Answer)
	*p = x
	return p
}

func (x Answer) String() string {
	return protoimpl.X.EnumStringOf(x.Descriptor(), protoreflect.EnumNumber(x))
}

func (Answer) Descriptor() protoreflect.EnumDescriptor {
	return file_shipelle_dashboard_v1_dashboard_proto_enumTypes[1].Descriptor()
}

func (Answer) Type() protoreflect.EnumType {
	return &file_shipelle_dashboard_v1_dashboard_proto_enumTypes[1]
}

func (x Answer) Number() protoreflect.EnumNumber {
	return protoreflect.EnumNumber(x)
}

func (Answer) EnumDescriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{1}
}

type App struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Name          string                 `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
	Image         string                 `protobuf:"bytes,2,opt,name=image,proto3" json:"image,omitempty"`
	Revision      string                 `protobuf:"bytes,3,opt,name=revision,proto3" json:"revision,omitempty"`
	Health        string                 `protobuf:"bytes,4,opt,name=health,proto3" json:"health,omitempty"`
	Replicas      int32                  `protobuf:"varint,5,opt,name=replicas,proto3" json:"replicas,omitempty"`
	Url           string                 `protobuf:"bytes,6,opt,name=url,proto3" json:"url,omitempty"`
	Urls          []string               `protobuf:"bytes,7,rep,name=urls,proto3" json:"urls,omitempty"`
	Access        string                 `protobuf:"bytes,8,opt,name=access,proto3" json:"access,omitempty"`
	Status        string                 `protobuf:"bytes,9,opt,name=status,proto3" json:"status,omitempty"`
	Protected     bool                   `protobuf:"varint,10,opt,name=protected,proto3" json:"protected,omitempty"`
	ProtectedBy   string                 `protobuf:"bytes,11,opt,name=protected_by,json=protectedBy,proto3" json:"protected_by,omitempty"`
	Tags          map[string]string      `protobuf:"bytes,12,rep,name=tags,proto3" json:"tags,omitempty" protobuf_key:"bytes,1,opt,name=key" protobuf_val:"bytes,2,opt,name=value"`
	Provisioning  string                 `protobuf:"bytes,13,opt,name=provisioning,proto3" json:"provisioning,omitempty"`
	RevisionState string                 `protobuf:"bytes,14,opt,name=revision_state,json=revisionState,proto3" json:"revision_state,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *App) Reset() {
	*x = App{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[0]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *App) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*App) ProtoMessage() {}

func (x *App) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[0]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*App) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{0}
}

func (x *App) GetName() string {
	if x != nil {
		return x.Name
	}
	return ""
}

func (x *App) GetImage() string {
	if x != nil {
		return x.Image
	}
	return ""
}

func (x *App) GetRevision() string {
	if x != nil {
		return x.Revision
	}
	return ""
}

func (x *App) GetHealth() string {
	if x != nil {
		return x.Health
	}
	return ""
}

func (x *App) GetReplicas() int32 {
	if x != nil {
		return x.Replicas
	}
	return 0
}

func (x *App) GetUrl() string {
	if x != nil {
		return x.Url
	}
	return ""
}

func (x *App) GetUrls() []string {
	if x != nil {
		return x.Urls
	}
	return nil
}

func (x *App) GetAccess() string {
	if x != nil {
		return x.Access
	}
	return ""
}

func (x *App) GetStatus() string {
	if x != nil {
		return x.Status
	}
	return ""
}

func (x *App) GetProtected() bool {
	if x != nil {
		return x.Protected
	}
	return false
}

func (x *App) GetProtectedBy() string {
	if x != nil {
		return x.ProtectedBy
	}
	return ""
}

func (x *App) GetTags() map[string]string {
	if x != nil {
		return x.Tags
	}
	return nil
}

func (x *App) GetProvisioning() string {
	if x != nil {
		return x.Provisioning
	}
	return ""
}

func (x *App) GetRevisionState() string {
	if x != nil {
		return x.RevisionState
	}
	return ""
}

type Revision struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Name          string                 `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
	Active        bool                   `protobuf:"varint,2,opt,name=active,proto3" json:"active,omitempty"`
	Traffic       int32                  `protobuf:"varint,3,opt,name=traffic,proto3" json:"traffic,omitempty"`
	Health        string                 `protobuf:"bytes,4,opt,name=health,proto3" json:"health,omitempty"`
	State         string                 `protobuf:"bytes,5,opt,name=state,proto3" json:"state,omitempty"`
	Replicas      int32                  `protobuf:"varint,6,opt,name=replicas,proto3" json:"replicas,omitempty"`
	CreatedUnixMs int64                  `protobuf:"varint,7,opt,name=created_unix_ms,json=createdUnixMs,proto3" json:"created_unix_ms,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Revision) Reset() {
	*x = Revision{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[1]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Revision) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Revision) ProtoMessage() {}

func (x *Revision) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[1]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Revision) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{1}
}

func (x *Revision) GetName() string {
	if x != nil {
		return x.Name
	}
	return ""
}

func (x *Revision) GetActive() bool {
	if x != nil {
		return x.Active
	}
	return false
}

func (x *Revision) GetTraffic() int32 {
	if x != nil {
		return x.Traffic
	}
	return 0
}

func (x *Revision) GetHealth() string {
	if x != nil {
		return x.Health
	}
	return ""
}

func (x *Revision) GetState() string {
	if x != nil {
		return x.State
	}
	return ""
}

func (x *Revision) GetReplicas() int32 {
	if x != nil {
		return x.Replicas
	}
	return 0
}

func (x *Revision) GetCreatedUnixMs() int64 {
	if x != nil {
		return x.CreatedUnixMs
	}
	return 0
}

type Port struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Port          int32                  `protobuf:"varint,1,opt,name=port,proto3" json:"port,omitempty"`
	Address       string                 `protobuf:"bytes,2,opt,name=address,proto3" json:"address,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Port) Reset() {
	*x = Port{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[2]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Port) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Port) ProtoMessage() {}

func (x *Port) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[2]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Port) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{2}
}

func (x *Port) GetPort() int32 {
	if x != nil {
		return x.Port
	}
	return 0
}

func (x *Port) GetAddress() string {
	if x != nil {
		return x.Address
	}
	return ""
}

type Provisioning struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	State         string                 `protobuf:"bytes,1,opt,name=state,proto3" json:"state,omitempty"`
	SinceUnixMs   int64                  `protobuf:"varint,2,opt,name=since_unix_ms,json=sinceUnixMs,proto3" json:"since_unix_ms,omitempty"`
	Stuck         bool                   `protobuf:"varint,3,opt,name=stuck,proto3" json:"stuck,omitempty"`
	Note          string                 `protobuf:"bytes,4,opt,name=note,proto3" json:"note,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Provisioning) Reset() {
	*x = Provisioning{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[3]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Provisioning) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Provisioning) ProtoMessage() {}

func (x *Provisioning) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[3]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Provisioning) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{3}
}

func (x *Provisioning) GetState() string {
	if x != nil {
		return x.State
	}
	return ""
}

func (x *Provisioning) GetSinceUnixMs() int64 {
	if x != nil {
		return x.SinceUnixMs
	}
	return 0
}

func (x *Provisioning) GetStuck() bool {
	if x != nil {
		return x.Stuck
	}
	return false
}

func (x *Provisioning) GetNote() string {
	if x != nil {
		return x.Note
	}
	return ""
}

type AppDetail struct {
	state            protoimpl.MessageState `protogen:"open.v1"`
	App              *App                   `protobuf:"bytes,1,opt,name=app,proto3" json:"app,omitempty"`
	Revisions        []*Revision            `protobuf:"bytes,2,rep,name=revisions,proto3" json:"revisions,omitempty"`
	LastDeployUnixMs int64                  `protobuf:"varint,3,opt,name=last_deploy_unix_ms,json=lastDeployUnixMs,proto3" json:"last_deploy_unix_ms,omitempty"`
	Ports            []*Port                `protobuf:"bytes,4,rep,name=ports,proto3" json:"ports,omitempty"`
	Provisioning     *Provisioning          `protobuf:"bytes,5,opt,name=provisioning,proto3" json:"provisioning,omitempty"`
	Identity         string                 `protobuf:"bytes,6,opt,name=identity,proto3" json:"identity,omitempty"`
	SecretNames      []string               `protobuf:"bytes,7,rep,name=secret_names,json=secretNames,proto3" json:"secret_names,omitempty"`
	SecretsError     string                 `protobuf:"bytes,8,opt,name=secrets_error,json=secretsError,proto3" json:"secrets_error,omitempty"`
	CollectedUnixMs  int64                  `protobuf:"varint,9,opt,name=collected_unix_ms,json=collectedUnixMs,proto3" json:"collected_unix_ms,omitempty"`
	Version          uint64                 `protobuf:"varint,10,opt,name=version,proto3" json:"version,omitempty"`
	unknownFields    protoimpl.UnknownFields
	sizeCache        protoimpl.SizeCache
}

func (x *AppDetail) Reset() {
	*x = AppDetail{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[4]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *AppDetail) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*AppDetail) ProtoMessage() {}

func (x *AppDetail) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[4]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*AppDetail) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{4}
}

func (x *AppDetail) GetApp() *App {
	if x != nil {
		return x.App
	}
	return nil
}

func (x *AppDetail) GetRevisions() []*Revision {
	if x != nil {
		return x.Revisions
	}
	return nil
}

func (x *AppDetail) GetLastDeployUnixMs() int64 {
	if x != nil {
		return x.LastDeployUnixMs
	}
	return 0
}

func (x *AppDetail) GetPorts() []*Port {
	if x != nil {
		return x.Ports
	}
	return nil
}

func (x *AppDetail) GetProvisioning() *Provisioning {
	if x != nil {
		return x.Provisioning
	}
	return nil
}

func (x *AppDetail) GetIdentity() string {
	if x != nil {
		return x.Identity
	}
	return ""
}

func (x *AppDetail) GetSecretNames() []string {
	if x != nil {
		return x.SecretNames
	}
	return nil
}

func (x *AppDetail) GetSecretsError() string {
	if x != nil {
		return x.SecretsError
	}
	return ""
}

func (x *AppDetail) GetCollectedUnixMs() int64 {
	if x != nil {
		return x.CollectedUnixMs
	}
	return 0
}

func (x *AppDetail) GetVersion() uint64 {
	if x != nil {
		return x.Version
	}
	return 0
}

type Snapshot struct {
	state           protoimpl.MessageState `protogen:"open.v1"`
	Apps            []*App                 `protobuf:"bytes,1,rep,name=apps,proto3" json:"apps,omitempty"`
	CollectedUnixMs int64                  `protobuf:"varint,2,opt,name=collected_unix_ms,json=collectedUnixMs,proto3" json:"collected_unix_ms,omitempty"`
	Version         uint64                 `protobuf:"varint,3,opt,name=version,proto3" json:"version,omitempty"`
	Error           string                 `protobuf:"bytes,4,opt,name=error,proto3" json:"error,omitempty"`
	Sandboxes       *Sandboxes             `protobuf:"bytes,5,opt,name=sandboxes,proto3" json:"sandboxes,omitempty"`
	unknownFields   protoimpl.UnknownFields
	sizeCache       protoimpl.SizeCache
}

func (x *Snapshot) Reset() {
	*x = Snapshot{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[5]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Snapshot) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Snapshot) ProtoMessage() {}

func (x *Snapshot) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[5]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Snapshot) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{5}
}

func (x *Snapshot) GetApps() []*App {
	if x != nil {
		return x.Apps
	}
	return nil
}

func (x *Snapshot) GetCollectedUnixMs() int64 {
	if x != nil {
		return x.CollectedUnixMs
	}
	return 0
}

func (x *Snapshot) GetVersion() uint64 {
	if x != nil {
		return x.Version
	}
	return 0
}

func (x *Snapshot) GetError() string {
	if x != nil {
		return x.Error
	}
	return ""
}

func (x *Snapshot) GetSandboxes() *Sandboxes {
	if x != nil {
		return x.Sandboxes
	}
	return nil
}

type Sandbox struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Id            string                 `protobuf:"bytes,1,opt,name=id,proto3" json:"id,omitempty"`
	Group         string                 `protobuf:"bytes,2,opt,name=group,proto3" json:"group,omitempty"`
	Labels        map[string]string      `protobuf:"bytes,3,rep,name=labels,proto3" json:"labels,omitempty" protobuf_key:"bytes,1,opt,name=key" protobuf_val:"bytes,2,opt,name=value"`
	Cpu           string                 `protobuf:"bytes,4,opt,name=cpu,proto3" json:"cpu,omitempty"`
	Memory        string                 `protobuf:"bytes,5,opt,name=memory,proto3" json:"memory,omitempty"`
	Disk          string                 `protobuf:"bytes,6,opt,name=disk,proto3" json:"disk,omitempty"`
	State         string                 `protobuf:"bytes,7,opt,name=state,proto3" json:"state,omitempty"`
	CreatedUnixMs int64                  `protobuf:"varint,8,opt,name=created_unix_ms,json=createdUnixMs,proto3" json:"created_unix_ms,omitempty"`
	App           string                 `protobuf:"bytes,9,opt,name=app,proto3" json:"app,omitempty"`
	Image         string                 `protobuf:"bytes,10,opt,name=image,proto3" json:"image,omitempty"`
	Revision      string                 `protobuf:"bytes,11,opt,name=revision,proto3" json:"revision,omitempty"`
	Superseded    bool                   `protobuf:"varint,12,opt,name=superseded,proto3" json:"superseded,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Sandbox) Reset() {
	*x = Sandbox{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[6]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Sandbox) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Sandbox) ProtoMessage() {}

func (x *Sandbox) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[6]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Sandbox) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{6}
}

func (x *Sandbox) GetId() string {
	if x != nil {
		return x.Id
	}
	return ""
}

func (x *Sandbox) GetGroup() string {
	if x != nil {
		return x.Group
	}
	return ""
}

func (x *Sandbox) GetLabels() map[string]string {
	if x != nil {
		return x.Labels
	}
	return nil
}

func (x *Sandbox) GetCpu() string {
	if x != nil {
		return x.Cpu
	}
	return ""
}

func (x *Sandbox) GetMemory() string {
	if x != nil {
		return x.Memory
	}
	return ""
}

func (x *Sandbox) GetDisk() string {
	if x != nil {
		return x.Disk
	}
	return ""
}

func (x *Sandbox) GetState() string {
	if x != nil {
		return x.State
	}
	return ""
}

func (x *Sandbox) GetCreatedUnixMs() int64 {
	if x != nil {
		return x.CreatedUnixMs
	}
	return 0
}

func (x *Sandbox) GetApp() string {
	if x != nil {
		return x.App
	}
	return ""
}

func (x *Sandbox) GetImage() string {
	if x != nil {
		return x.Image
	}
	return ""
}

func (x *Sandbox) GetRevision() string {
	if x != nil {
		return x.Revision
	}
	return ""
}

func (x *Sandbox) GetSuperseded() bool {
	if x != nil {
		return x.Superseded
	}
	return false
}

type UnreadSandboxGroup struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Group         string                 `protobuf:"bytes,1,opt,name=group,proto3" json:"group,omitempty"`
	Error         string                 `protobuf:"bytes,2,opt,name=error,proto3" json:"error,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *UnreadSandboxGroup) Reset() {
	*x = UnreadSandboxGroup{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[7]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *UnreadSandboxGroup) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*UnreadSandboxGroup) ProtoMessage() {}

func (x *UnreadSandboxGroup) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[7]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*UnreadSandboxGroup) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{7}
}

func (x *UnreadSandboxGroup) GetGroup() string {
	if x != nil {
		return x.Group
	}
	return ""
}

func (x *UnreadSandboxGroup) GetError() string {
	if x != nil {
		return x.Error
	}
	return ""
}

type Sandboxes struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	List          []*Sandbox             `protobuf:"bytes,1,rep,name=list,proto3" json:"list,omitempty"`
	Unread        []*UnreadSandboxGroup  `protobuf:"bytes,2,rep,name=unread,proto3" json:"unread,omitempty"`
	Pending       bool                   `protobuf:"varint,3,opt,name=pending,proto3" json:"pending,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Sandboxes) Reset() {
	*x = Sandboxes{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[8]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Sandboxes) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Sandboxes) ProtoMessage() {}

func (x *Sandboxes) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[8]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Sandboxes) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{8}
}

func (x *Sandboxes) GetList() []*Sandbox {
	if x != nil {
		return x.List
	}
	return nil
}

func (x *Sandboxes) GetUnread() []*UnreadSandboxGroup {
	if x != nil {
		return x.Unread
	}
	return nil
}

func (x *Sandboxes) GetPending() bool {
	if x != nil {
		return x.Pending
	}
	return false
}

type DataSource struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Kind          DataSourceKind         `protobuf:"varint,1,opt,name=kind,proto3,enum=shipelle.dashboard.v1.DataSourceKind" json:"kind,omitempty"`
	Name          string                 `protobuf:"bytes,2,opt,name=name,proto3" json:"name,omitempty"`
	Host          string                 `protobuf:"bytes,3,opt,name=host,proto3" json:"host,omitempty"`
	Answer        Answer                 `protobuf:"varint,4,opt,name=answer,proto3,enum=shipelle.dashboard.v1.Answer" json:"answer,omitempty"`
	Apps          []string               `protobuf:"bytes,5,rep,name=apps,proto3" json:"apps,omitempty"`
	Unlisted      bool                   `protobuf:"varint,6,opt,name=unlisted,proto3" json:"unlisted,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *DataSource) Reset() {
	*x = DataSource{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[9]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *DataSource) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*DataSource) ProtoMessage() {}

func (x *DataSource) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[9]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*DataSource) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{9}
}

func (x *DataSource) GetKind() DataSourceKind {
	if x != nil {
		return x.Kind
	}
	return DataSourceKind_DATA_SOURCE_KIND_UNSPECIFIED
}

func (x *DataSource) GetName() string {
	if x != nil {
		return x.Name
	}
	return ""
}

func (x *DataSource) GetHost() string {
	if x != nil {
		return x.Host
	}
	return ""
}

func (x *DataSource) GetAnswer() Answer {
	if x != nil {
		return x.Answer
	}
	return Answer_ANSWER_UNSPECIFIED
}

func (x *DataSource) GetApps() []string {
	if x != nil {
		return x.Apps
	}
	return nil
}

func (x *DataSource) GetUnlisted() bool {
	if x != nil {
		return x.Unlisted
	}
	return false
}

type DataSources struct {
	state           protoimpl.MessageState `protogen:"open.v1"`
	List            []*DataSource          `protobuf:"bytes,1,rep,name=list,proto3" json:"list,omitempty"`
	Unread          []DataSourceKind       `protobuf:"varint,2,rep,packed,name=unread,proto3,enum=shipelle.dashboard.v1.DataSourceKind" json:"unread,omitempty"`
	Pending         bool                   `protobuf:"varint,3,opt,name=pending,proto3" json:"pending,omitempty"`
	CollectedUnixMs int64                  `protobuf:"varint,4,opt,name=collected_unix_ms,json=collectedUnixMs,proto3" json:"collected_unix_ms,omitempty"`
	Version         uint64                 `protobuf:"varint,5,opt,name=version,proto3" json:"version,omitempty"`
	Error           string                 `protobuf:"bytes,6,opt,name=error,proto3" json:"error,omitempty"`
	unknownFields   protoimpl.UnknownFields
	sizeCache       protoimpl.SizeCache
}

func (x *DataSources) Reset() {
	*x = DataSources{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[10]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *DataSources) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*DataSources) ProtoMessage() {}

func (x *DataSources) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[10]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*DataSources) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{10}
}

func (x *DataSources) GetList() []*DataSource {
	if x != nil {
		return x.List
	}
	return nil
}

func (x *DataSources) GetUnread() []DataSourceKind {
	if x != nil {
		return x.Unread
	}
	return nil
}

func (x *DataSources) GetPending() bool {
	if x != nil {
		return x.Pending
	}
	return false
}

func (x *DataSources) GetCollectedUnixMs() int64 {
	if x != nil {
		return x.CollectedUnixMs
	}
	return 0
}

func (x *DataSources) GetVersion() uint64 {
	if x != nil {
		return x.Version
	}
	return 0
}

func (x *DataSources) GetError() string {
	if x != nil {
		return x.Error
	}
	return ""
}

type ListDataSourcesRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Caller        *Caller                `protobuf:"bytes,1,opt,name=caller,proto3" json:"caller,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *ListDataSourcesRequest) Reset() {
	*x = ListDataSourcesRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[11]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *ListDataSourcesRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*ListDataSourcesRequest) ProtoMessage() {}

func (x *ListDataSourcesRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[11]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*ListDataSourcesRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{11}
}

func (x *ListDataSourcesRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

type ListAppsRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Caller        *Caller                `protobuf:"bytes,1,opt,name=caller,proto3" json:"caller,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *ListAppsRequest) Reset() {
	*x = ListAppsRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[12]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *ListAppsRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*ListAppsRequest) ProtoMessage() {}

func (x *ListAppsRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[12]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*ListAppsRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{12}
}

func (x *ListAppsRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

type GetAppRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Name          string                 `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
	Caller        *Caller                `protobuf:"bytes,2,opt,name=caller,proto3" json:"caller,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *GetAppRequest) Reset() {
	*x = GetAppRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[13]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *GetAppRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*GetAppRequest) ProtoMessage() {}

func (x *GetAppRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[13]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*GetAppRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{13}
}

func (x *GetAppRequest) GetName() string {
	if x != nil {
		return x.Name
	}
	return ""
}

func (x *GetAppRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

type Caller struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Name          string                 `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
	Oid           string                 `protobuf:"bytes,2,opt,name=oid,proto3" json:"oid,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Caller) Reset() {
	*x = Caller{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[14]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Caller) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Caller) ProtoMessage() {}

func (x *Caller) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[14]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Caller) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{14}
}

func (x *Caller) GetName() string {
	if x != nil {
		return x.Name
	}
	return ""
}

func (x *Caller) GetOid() string {
	if x != nil {
		return x.Oid
	}
	return ""
}

type AppLogsRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Name          string                 `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
	Since         string                 `protobuf:"bytes,2,opt,name=since,proto3" json:"since,omitempty"`
	Caller        *Caller                `protobuf:"bytes,3,opt,name=caller,proto3" json:"caller,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *AppLogsRequest) Reset() {
	*x = AppLogsRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[15]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *AppLogsRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*AppLogsRequest) ProtoMessage() {}

func (x *AppLogsRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[15]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*AppLogsRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{15}
}

func (x *AppLogsRequest) GetName() string {
	if x != nil {
		return x.Name
	}
	return ""
}

func (x *AppLogsRequest) GetSince() string {
	if x != nil {
		return x.Since
	}
	return ""
}

func (x *AppLogsRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

type LogLine struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	TimeUnixMs    int64                  `protobuf:"varint,1,opt,name=time_unix_ms,json=timeUnixMs,proto3" json:"time_unix_ms,omitempty"`
	Revision      string                 `protobuf:"bytes,2,opt,name=revision,proto3" json:"revision,omitempty"`
	Stream        string                 `protobuf:"bytes,3,opt,name=stream,proto3" json:"stream,omitempty"`
	Line          string                 `protobuf:"bytes,4,opt,name=line,proto3" json:"line,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *LogLine) Reset() {
	*x = LogLine{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[16]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *LogLine) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*LogLine) ProtoMessage() {}

func (x *LogLine) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[16]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*LogLine) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{16}
}

func (x *LogLine) GetTimeUnixMs() int64 {
	if x != nil {
		return x.TimeUnixMs
	}
	return 0
}

func (x *LogLine) GetRevision() string {
	if x != nil {
		return x.Revision
	}
	return ""
}

func (x *LogLine) GetStream() string {
	if x != nil {
		return x.Stream
	}
	return ""
}

func (x *LogLine) GetLine() string {
	if x != nil {
		return x.Line
	}
	return ""
}

type Logs struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Lines         []*LogLine             `protobuf:"bytes,1,rep,name=lines,proto3" json:"lines,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Logs) Reset() {
	*x = Logs{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[17]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Logs) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Logs) ProtoMessage() {}

func (x *Logs) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[17]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Logs) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{17}
}

func (x *Logs) GetLines() []*LogLine {
	if x != nil {
		return x.Lines
	}
	return nil
}

type AppLoadRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Name          string                 `protobuf:"bytes,1,opt,name=name,proto3" json:"name,omitempty"`
	Caller        *Caller                `protobuf:"bytes,2,opt,name=caller,proto3" json:"caller,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *AppLoadRequest) Reset() {
	*x = AppLoadRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[18]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *AppLoadRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*AppLoadRequest) ProtoMessage() {}

func (x *AppLoadRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[18]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*AppLoadRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{18}
}

func (x *AppLoadRequest) GetName() string {
	if x != nil {
		return x.Name
	}
	return ""
}

func (x *AppLoadRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

type Metric struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Average       *float64               `protobuf:"fixed64,1,opt,name=average,proto3,oneof" json:"average,omitempty"`
	Maximum       *float64               `protobuf:"fixed64,2,opt,name=maximum,proto3,oneof" json:"maximum,omitempty"`
	Total         *float64               `protobuf:"fixed64,3,opt,name=total,proto3,oneof" json:"total,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Metric) Reset() {
	*x = Metric{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[19]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Metric) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Metric) ProtoMessage() {}

func (x *Metric) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[19]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Metric) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{19}
}

func (x *Metric) GetAverage() float64 {
	if x != nil && x.Average != nil {
		return *x.Average
	}
	return 0
}

func (x *Metric) GetMaximum() float64 {
	if x != nil && x.Maximum != nil {
		return *x.Maximum
	}
	return 0
}

func (x *Metric) GetTotal() float64 {
	if x != nil && x.Total != nil {
		return *x.Total
	}
	return 0
}

type Load struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Requests      *Metric                `protobuf:"bytes,1,opt,name=requests,proto3" json:"requests,omitempty"`
	Errors        *Metric                `protobuf:"bytes,2,opt,name=errors,proto3" json:"errors,omitempty"`
	ResponseMs    *Metric                `protobuf:"bytes,3,opt,name=response_ms,json=responseMs,proto3" json:"response_ms,omitempty"`
	NanoCores     *Metric                `protobuf:"bytes,4,opt,name=nano_cores,json=nanoCores,proto3" json:"nano_cores,omitempty"`
	MemoryBytes   *Metric                `protobuf:"bytes,5,opt,name=memory_bytes,json=memoryBytes,proto3" json:"memory_bytes,omitempty"`
	Replicas      *Metric                `protobuf:"bytes,6,opt,name=replicas,proto3" json:"replicas,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *Load) Reset() {
	*x = Load{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[20]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Load) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Load) ProtoMessage() {}

func (x *Load) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[20]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Load) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{20}
}

func (x *Load) GetRequests() *Metric {
	if x != nil {
		return x.Requests
	}
	return nil
}

func (x *Load) GetErrors() *Metric {
	if x != nil {
		return x.Errors
	}
	return nil
}

func (x *Load) GetResponseMs() *Metric {
	if x != nil {
		return x.ResponseMs
	}
	return nil
}

func (x *Load) GetNanoCores() *Metric {
	if x != nil {
		return x.NanoCores
	}
	return nil
}

func (x *Load) GetMemoryBytes() *Metric {
	if x != nil {
		return x.MemoryBytes
	}
	return nil
}

func (x *Load) GetReplicas() *Metric {
	if x != nil {
		return x.Replicas
	}
	return nil
}

type ActRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	App           string                 `protobuf:"bytes,1,opt,name=app,proto3" json:"app,omitempty"`
	Action        string                 `protobuf:"bytes,2,opt,name=action,proto3" json:"action,omitempty"`
	Min           int32                  `protobuf:"varint,3,opt,name=min,proto3" json:"min,omitempty"`
	Max           int32                  `protobuf:"varint,4,opt,name=max,proto3" json:"max,omitempty"`
	Caller        *Caller                `protobuf:"bytes,5,opt,name=caller,proto3" json:"caller,omitempty"`
	Confirm       string                 `protobuf:"bytes,6,opt,name=confirm,proto3" json:"confirm,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *ActRequest) Reset() {
	*x = ActRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[21]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *ActRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*ActRequest) ProtoMessage() {}

func (x *ActRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[21]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*ActRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{21}
}

func (x *ActRequest) GetApp() string {
	if x != nil {
		return x.App
	}
	return ""
}

func (x *ActRequest) GetAction() string {
	if x != nil {
		return x.Action
	}
	return ""
}

func (x *ActRequest) GetMin() int32 {
	if x != nil {
		return x.Min
	}
	return 0
}

func (x *ActRequest) GetMax() int32 {
	if x != nil {
		return x.Max
	}
	return 0
}

func (x *ActRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

func (x *ActRequest) GetConfirm() string {
	if x != nil {
		return x.Confirm
	}
	return ""
}

type ActReply struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Outcome       string                 `protobuf:"bytes,1,opt,name=outcome,proto3" json:"outcome,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *ActReply) Reset() {
	*x = ActReply{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[22]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *ActReply) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*ActReply) ProtoMessage() {}

func (x *ActReply) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[22]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*ActReply) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{22}
}

func (x *ActReply) GetOutcome() string {
	if x != nil {
		return x.Outcome
	}
	return ""
}

type RefreshRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Reason        string                 `protobuf:"bytes,1,opt,name=reason,proto3" json:"reason,omitempty"`
	Caller        *Caller                `protobuf:"bytes,2,opt,name=caller,proto3" json:"caller,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *RefreshRequest) Reset() {
	*x = RefreshRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[23]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *RefreshRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*RefreshRequest) ProtoMessage() {}

func (x *RefreshRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[23]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*RefreshRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{23}
}

func (x *RefreshRequest) GetReason() string {
	if x != nil {
		return x.Reason
	}
	return ""
}

func (x *RefreshRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

type RefreshReply struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	CollectId     uint64                 `protobuf:"varint,1,opt,name=collect_id,json=collectId,proto3" json:"collect_id,omitempty"`
	Started       bool                   `protobuf:"varint,2,opt,name=started,proto3" json:"started,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *RefreshReply) Reset() {
	*x = RefreshReply{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[24]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *RefreshReply) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*RefreshReply) ProtoMessage() {}

func (x *RefreshReply) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[24]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*RefreshReply) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{24}
}

func (x *RefreshReply) GetCollectId() uint64 {
	if x != nil {
		return x.CollectId
	}
	return 0
}

func (x *RefreshReply) GetStarted() bool {
	if x != nil {
		return x.Started
	}
	return false
}

type WatchRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	SinceVersion  *uint64                `protobuf:"varint,1,opt,name=since_version,json=sinceVersion,proto3,oneof" json:"since_version,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *WatchRequest) Reset() {
	*x = WatchRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[25]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *WatchRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*WatchRequest) ProtoMessage() {}

func (x *WatchRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[25]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*WatchRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{25}
}

func (x *WatchRequest) GetSinceVersion() uint64 {
	if x != nil && x.SinceVersion != nil {
		return *x.SinceVersion
	}
	return 0
}

type Change struct {
	state           protoimpl.MessageState `protogen:"open.v1"`
	Version         uint64                 `protobuf:"varint,1,opt,name=version,proto3" json:"version,omitempty"`
	CollectedUnixMs int64                  `protobuf:"varint,2,opt,name=collected_unix_ms,json=collectedUnixMs,proto3" json:"collected_unix_ms,omitempty"`
	Changed         []string               `protobuf:"bytes,3,rep,name=changed,proto3" json:"changed,omitempty"`
	Removed         []string               `protobuf:"bytes,4,rep,name=removed,proto3" json:"removed,omitempty"`
	Sandboxes       bool                   `protobuf:"varint,5,opt,name=sandboxes,proto3" json:"sandboxes,omitempty"`
	Resync          bool                   `protobuf:"varint,6,opt,name=resync,proto3" json:"resync,omitempty"`
	DataSources     bool                   `protobuf:"varint,7,opt,name=data_sources,json=dataSources,proto3" json:"data_sources,omitempty"`
	unknownFields   protoimpl.UnknownFields
	sizeCache       protoimpl.SizeCache
}

func (x *Change) Reset() {
	*x = Change{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[26]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Change) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Change) ProtoMessage() {}

func (x *Change) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[26]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Change) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{26}
}

func (x *Change) GetVersion() uint64 {
	if x != nil {
		return x.Version
	}
	return 0
}

func (x *Change) GetCollectedUnixMs() int64 {
	if x != nil {
		return x.CollectedUnixMs
	}
	return 0
}

func (x *Change) GetChanged() []string {
	if x != nil {
		return x.Changed
	}
	return nil
}

func (x *Change) GetRemoved() []string {
	if x != nil {
		return x.Removed
	}
	return nil
}

func (x *Change) GetSandboxes() bool {
	if x != nil {
		return x.Sandboxes
	}
	return false
}

func (x *Change) GetResync() bool {
	if x != nil {
		return x.Resync
	}
	return false
}

func (x *Change) GetDataSources() bool {
	if x != nil {
		return x.DataSources
	}
	return false
}

type GetSettingsRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Caller        *Caller                `protobuf:"bytes,1,opt,name=caller,proto3" json:"caller,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *GetSettingsRequest) Reset() {
	*x = GetSettingsRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[27]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *GetSettingsRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*GetSettingsRequest) ProtoMessage() {}

func (x *GetSettingsRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[27]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*GetSettingsRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{27}
}

func (x *GetSettingsRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

type Settings struct {
	state            protoimpl.MessageState `protogen:"open.v1"`
	Effective        string                 `protobuf:"bytes,1,opt,name=effective,proto3" json:"effective,omitempty"`
	EffectiveBy      string                 `protobuf:"bytes,2,opt,name=effective_by,json=effectiveBy,proto3" json:"effective_by,omitempty"`
	UserAgents       string                 `protobuf:"bytes,3,opt,name=user_agents,json=userAgents,proto3" json:"user_agents,omitempty"`
	UserUpdated      string                 `protobuf:"bytes,4,opt,name=user_updated,json=userUpdated,proto3" json:"user_updated,omitempty"`
	CompanyDefault   string                 `protobuf:"bytes,5,opt,name=company_default,json=companyDefault,proto3" json:"company_default,omitempty"`
	CompanyDenyAll   bool                   `protobuf:"varint,6,opt,name=company_deny_all,json=companyDenyAll,proto3" json:"company_deny_all,omitempty"`
	CompanyUpdatedBy string                 `protobuf:"bytes,7,opt,name=company_updated_by,json=companyUpdatedBy,proto3" json:"company_updated_by,omitempty"`
	CompanyUpdated   string                 `protobuf:"bytes,8,opt,name=company_updated,json=companyUpdated,proto3" json:"company_updated,omitempty"`
	Admin            bool                   `protobuf:"varint,9,opt,name=admin,proto3" json:"admin,omitempty"`
	Admins           int32                  `protobuf:"varint,10,opt,name=admins,proto3" json:"admins,omitempty"`
	unknownFields    protoimpl.UnknownFields
	sizeCache        protoimpl.SizeCache
}

func (x *Settings) Reset() {
	*x = Settings{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[28]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Settings) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Settings) ProtoMessage() {}

func (x *Settings) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[28]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*Settings) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{28}
}

func (x *Settings) GetEffective() string {
	if x != nil {
		return x.Effective
	}
	return ""
}

func (x *Settings) GetEffectiveBy() string {
	if x != nil {
		return x.EffectiveBy
	}
	return ""
}

func (x *Settings) GetUserAgents() string {
	if x != nil {
		return x.UserAgents
	}
	return ""
}

func (x *Settings) GetUserUpdated() string {
	if x != nil {
		return x.UserUpdated
	}
	return ""
}

func (x *Settings) GetCompanyDefault() string {
	if x != nil {
		return x.CompanyDefault
	}
	return ""
}

func (x *Settings) GetCompanyDenyAll() bool {
	if x != nil {
		return x.CompanyDenyAll
	}
	return false
}

func (x *Settings) GetCompanyUpdatedBy() string {
	if x != nil {
		return x.CompanyUpdatedBy
	}
	return ""
}

func (x *Settings) GetCompanyUpdated() string {
	if x != nil {
		return x.CompanyUpdated
	}
	return ""
}

func (x *Settings) GetAdmin() bool {
	if x != nil {
		return x.Admin
	}
	return false
}

func (x *Settings) GetAdmins() int32 {
	if x != nil {
		return x.Admins
	}
	return 0
}

type SetUserSettingRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Caller        *Caller                `protobuf:"bytes,1,opt,name=caller,proto3" json:"caller,omitempty"`
	Agents        string                 `protobuf:"bytes,2,opt,name=agents,proto3" json:"agents,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *SetUserSettingRequest) Reset() {
	*x = SetUserSettingRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[29]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *SetUserSettingRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*SetUserSettingRequest) ProtoMessage() {}

func (x *SetUserSettingRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[29]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*SetUserSettingRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{29}
}

func (x *SetUserSettingRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

func (x *SetUserSettingRequest) GetAgents() string {
	if x != nil {
		return x.Agents
	}
	return ""
}

type SetCompanySettingRequest struct {
	state          protoimpl.MessageState `protogen:"open.v1"`
	Caller         *Caller                `protobuf:"bytes,1,opt,name=caller,proto3" json:"caller,omitempty"`
	CompanyDefault string                 `protobuf:"bytes,2,opt,name=company_default,json=companyDefault,proto3" json:"company_default,omitempty"`
	DenyAll        bool                   `protobuf:"varint,3,opt,name=deny_all,json=denyAll,proto3" json:"deny_all,omitempty"`
	unknownFields  protoimpl.UnknownFields
	sizeCache      protoimpl.SizeCache
}

func (x *SetCompanySettingRequest) Reset() {
	*x = SetCompanySettingRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[30]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *SetCompanySettingRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*SetCompanySettingRequest) ProtoMessage() {}

func (x *SetCompanySettingRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[30]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*SetCompanySettingRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{30}
}

func (x *SetCompanySettingRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

func (x *SetCompanySettingRequest) GetCompanyDefault() string {
	if x != nil {
		return x.CompanyDefault
	}
	return ""
}

func (x *SetCompanySettingRequest) GetDenyAll() bool {
	if x != nil {
		return x.DenyAll
	}
	return false
}

type GetSecretAccessRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Caller        *Caller                `protobuf:"bytes,1,opt,name=caller,proto3" json:"caller,omitempty"`
	Scope         string                 `protobuf:"bytes,2,opt,name=scope,proto3" json:"scope,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *GetSecretAccessRequest) Reset() {
	*x = GetSecretAccessRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[31]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *GetSecretAccessRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*GetSecretAccessRequest) ProtoMessage() {}

func (x *GetSecretAccessRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[31]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*GetSecretAccessRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{31}
}

func (x *GetSecretAccessRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

func (x *GetSecretAccessRequest) GetScope() string {
	if x != nil {
		return x.Scope
	}
	return ""
}

type SecretAccess struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Scope         string                 `protobuf:"bytes,1,opt,name=scope,proto3" json:"scope,omitempty"`
	AccessDefault string                 `protobuf:"bytes,2,opt,name=access_default,json=accessDefault,proto3" json:"access_default,omitempty"`
	OperatorOnly  []string               `protobuf:"bytes,3,rep,name=operator_only,json=operatorOnly,proto3" json:"operator_only,omitempty"`
	Names         []string               `protobuf:"bytes,4,rep,name=names,proto3" json:"names,omitempty"`
	UpdatedBy     string                 `protobuf:"bytes,5,opt,name=updated_by,json=updatedBy,proto3" json:"updated_by,omitempty"`
	Updated       string                 `protobuf:"bytes,6,opt,name=updated,proto3" json:"updated,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *SecretAccess) Reset() {
	*x = SecretAccess{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[32]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *SecretAccess) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*SecretAccess) ProtoMessage() {}

func (x *SecretAccess) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[32]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*SecretAccess) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{32}
}

func (x *SecretAccess) GetScope() string {
	if x != nil {
		return x.Scope
	}
	return ""
}

func (x *SecretAccess) GetAccessDefault() string {
	if x != nil {
		return x.AccessDefault
	}
	return ""
}

func (x *SecretAccess) GetOperatorOnly() []string {
	if x != nil {
		return x.OperatorOnly
	}
	return nil
}

func (x *SecretAccess) GetNames() []string {
	if x != nil {
		return x.Names
	}
	return nil
}

func (x *SecretAccess) GetUpdatedBy() string {
	if x != nil {
		return x.UpdatedBy
	}
	return ""
}

func (x *SecretAccess) GetUpdated() string {
	if x != nil {
		return x.Updated
	}
	return ""
}

type SetSecretAccessRequest struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	Caller        *Caller                `protobuf:"bytes,1,opt,name=caller,proto3" json:"caller,omitempty"`
	Scope         string                 `protobuf:"bytes,2,opt,name=scope,proto3" json:"scope,omitempty"`
	AccessDefault string                 `protobuf:"bytes,3,opt,name=access_default,json=accessDefault,proto3" json:"access_default,omitempty"`
	OperatorOnly  []string               `protobuf:"bytes,4,rep,name=operator_only,json=operatorOnly,proto3" json:"operator_only,omitempty"`
	All           []string               `protobuf:"bytes,5,rep,name=all,proto3" json:"all,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *SetSecretAccessRequest) Reset() {
	*x = SetSecretAccessRequest{}
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[33]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *SetSecretAccessRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*SetSecretAccessRequest) ProtoMessage() {}

func (x *SetSecretAccessRequest) ProtoReflect() protoreflect.Message {
	mi := &file_shipelle_dashboard_v1_dashboard_proto_msgTypes[33]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*SetSecretAccessRequest) Descriptor() ([]byte, []int) {
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP(), []int{33}
}

func (x *SetSecretAccessRequest) GetCaller() *Caller {
	if x != nil {
		return x.Caller
	}
	return nil
}

func (x *SetSecretAccessRequest) GetScope() string {
	if x != nil {
		return x.Scope
	}
	return ""
}

func (x *SetSecretAccessRequest) GetAccessDefault() string {
	if x != nil {
		return x.AccessDefault
	}
	return ""
}

func (x *SetSecretAccessRequest) GetOperatorOnly() []string {
	if x != nil {
		return x.OperatorOnly
	}
	return nil
}

func (x *SetSecretAccessRequest) GetAll() []string {
	if x != nil {
		return x.All
	}
	return nil
}

var File_shipelle_dashboard_v1_dashboard_proto protoreflect.FileDescriptor

const file_shipelle_dashboard_v1_dashboard_proto_rawDesc = "" +
	"\n" +
	"%shipelle/dashboard/v1/dashboard.proto\x12\x15shipelle.dashboard.v1\"\xd4\x03\n" +
	"\x03App\x12\x12\n" +
	"\x04name\x18\x01 \x01(\tR\x04name\x12\x14\n" +
	"\x05image\x18\x02 \x01(\tR\x05image\x12\x1a\n" +
	"\brevision\x18\x03 \x01(\tR\brevision\x12\x16\n" +
	"\x06health\x18\x04 \x01(\tR\x06health\x12\x1a\n" +
	"\breplicas\x18\x05 \x01(\x05R\breplicas\x12\x10\n" +
	"\x03url\x18\x06 \x01(\tR\x03url\x12\x12\n" +
	"\x04urls\x18\a \x03(\tR\x04urls\x12\x16\n" +
	"\x06access\x18\b \x01(\tR\x06access\x12\x16\n" +
	"\x06status\x18\t \x01(\tR\x06status\x12\x1c\n" +
	"\tprotected\x18\n" +
	" \x01(\bR\tprotected\x12!\n" +
	"\fprotected_by\x18\v \x01(\tR\vprotectedBy\x128\n" +
	"\x04tags\x18\f \x03(\v2$.shipelle.dashboard.v1.App.TagsEntryR\x04tags\x12\"\n" +
	"\fprovisioning\x18\r \x01(\tR\fprovisioning\x12%\n" +
	"\x0erevision_state\x18\x0e \x01(\tR\rrevisionState\x1a7\n" +
	"\tTagsEntry\x12\x10\n" +
	"\x03key\x18\x01 \x01(\tR\x03key\x12\x14\n" +
	"\x05value\x18\x02 \x01(\tR\x05value:\x028\x01\"\xc2\x01\n" +
	"\bRevision\x12\x12\n" +
	"\x04name\x18\x01 \x01(\tR\x04name\x12\x16\n" +
	"\x06active\x18\x02 \x01(\bR\x06active\x12\x18\n" +
	"\atraffic\x18\x03 \x01(\x05R\atraffic\x12\x16\n" +
	"\x06health\x18\x04 \x01(\tR\x06health\x12\x14\n" +
	"\x05state\x18\x05 \x01(\tR\x05state\x12\x1a\n" +
	"\breplicas\x18\x06 \x01(\x05R\breplicas\x12&\n" +
	"\x0fcreated_unix_ms\x18\a \x01(\x03R\rcreatedUnixMs\"4\n" +
	"\x04Port\x12\x12\n" +
	"\x04port\x18\x01 \x01(\x05R\x04port\x12\x18\n" +
	"\aaddress\x18\x02 \x01(\tR\aaddress\"r\n" +
	"\fProvisioning\x12\x14\n" +
	"\x05state\x18\x01 \x01(\tR\x05state\x12\"\n" +
	"\rsince_unix_ms\x18\x02 \x01(\x03R\vsinceUnixMs\x12\x14\n" +
	"\x05stuck\x18\x03 \x01(\bR\x05stuck\x12\x12\n" +
	"\x04note\x18\x04 \x01(\tR\x04note\"\xcd\x03\n" +
	"\tAppDetail\x12,\n" +
	"\x03app\x18\x01 \x01(\v2\x1a.shipelle.dashboard.v1.AppR\x03app\x12=\n" +
	"\trevisions\x18\x02 \x03(\v2\x1f.shipelle.dashboard.v1.RevisionR\trevisions\x12-\n" +
	"\x13last_deploy_unix_ms\x18\x03 \x01(\x03R\x10lastDeployUnixMs\x121\n" +
	"\x05ports\x18\x04 \x03(\v2\x1b.shipelle.dashboard.v1.PortR\x05ports\x12G\n" +
	"\fprovisioning\x18\x05 \x01(\v2#.shipelle.dashboard.v1.ProvisioningR\fprovisioning\x12\x1a\n" +
	"\bidentity\x18\x06 \x01(\tR\bidentity\x12!\n" +
	"\fsecret_names\x18\a \x03(\tR\vsecretNames\x12#\n" +
	"\rsecrets_error\x18\b \x01(\tR\fsecretsError\x12*\n" +
	"\x11collected_unix_ms\x18\t \x01(\x03R\x0fcollectedUnixMs\x12\x18\n" +
	"\aversion\x18\n" +
	" \x01(\x04R\aversion\"\xd6\x01\n" +
	"\bSnapshot\x12.\n" +
	"\x04apps\x18\x01 \x03(\v2\x1a.shipelle.dashboard.v1.AppR\x04apps\x12*\n" +
	"\x11collected_unix_ms\x18\x02 \x01(\x03R\x0fcollectedUnixMs\x12\x18\n" +
	"\aversion\x18\x03 \x01(\x04R\aversion\x12\x14\n" +
	"\x05error\x18\x04 \x01(\tR\x05error\x12>\n" +
	"\tsandboxes\x18\x05 \x01(\v2 .shipelle.dashboard.v1.SandboxesR\tsandboxes\"\x8e\x03\n" +
	"\aSandbox\x12\x0e\n" +
	"\x02id\x18\x01 \x01(\tR\x02id\x12\x14\n" +
	"\x05group\x18\x02 \x01(\tR\x05group\x12B\n" +
	"\x06labels\x18\x03 \x03(\v2*.shipelle.dashboard.v1.Sandbox.LabelsEntryR\x06labels\x12\x10\n" +
	"\x03cpu\x18\x04 \x01(\tR\x03cpu\x12\x16\n" +
	"\x06memory\x18\x05 \x01(\tR\x06memory\x12\x12\n" +
	"\x04disk\x18\x06 \x01(\tR\x04disk\x12\x14\n" +
	"\x05state\x18\a \x01(\tR\x05state\x12&\n" +
	"\x0fcreated_unix_ms\x18\b \x01(\x03R\rcreatedUnixMs\x12\x10\n" +
	"\x03app\x18\t \x01(\tR\x03app\x12\x14\n" +
	"\x05image\x18\n" +
	" \x01(\tR\x05image\x12\x1a\n" +
	"\brevision\x18\v \x01(\tR\brevision\x12\x1e\n" +
	"\n" +
	"superseded\x18\f \x01(\bR\n" +
	"superseded\x1a9\n" +
	"\vLabelsEntry\x12\x10\n" +
	"\x03key\x18\x01 \x01(\tR\x03key\x12\x14\n" +
	"\x05value\x18\x02 \x01(\tR\x05value:\x028\x01\"@\n" +
	"\x12UnreadSandboxGroup\x12\x14\n" +
	"\x05group\x18\x01 \x01(\tR\x05group\x12\x14\n" +
	"\x05error\x18\x02 \x01(\tR\x05error\"\x9c\x01\n" +
	"\tSandboxes\x122\n" +
	"\x04list\x18\x01 \x03(\v2\x1e.shipelle.dashboard.v1.SandboxR\x04list\x12A\n" +
	"\x06unread\x18\x02 \x03(\v2).shipelle.dashboard.v1.UnreadSandboxGroupR\x06unread\x12\x18\n" +
	"\apending\x18\x03 \x01(\bR\apending\"\xd6\x01\n" +
	"\n" +
	"DataSource\x129\n" +
	"\x04kind\x18\x01 \x01(\x0e2%.shipelle.dashboard.v1.DataSourceKindR\x04kind\x12\x12\n" +
	"\x04name\x18\x02 \x01(\tR\x04name\x12\x12\n" +
	"\x04host\x18\x03 \x01(\tR\x04host\x125\n" +
	"\x06answer\x18\x04 \x01(\x0e2\x1d.shipelle.dashboard.v1.AnswerR\x06answer\x12\x12\n" +
	"\x04apps\x18\x05 \x03(\tR\x04apps\x12\x1a\n" +
	"\bunlisted\x18\x06 \x01(\bR\bunlisted\"\xf9\x01\n" +
	"\vDataSources\x125\n" +
	"\x04list\x18\x01 \x03(\v2!.shipelle.dashboard.v1.DataSourceR\x04list\x12=\n" +
	"\x06unread\x18\x02 \x03(\x0e2%.shipelle.dashboard.v1.DataSourceKindR\x06unread\x12\x18\n" +
	"\apending\x18\x03 \x01(\bR\apending\x12*\n" +
	"\x11collected_unix_ms\x18\x04 \x01(\x03R\x0fcollectedUnixMs\x12\x18\n" +
	"\aversion\x18\x05 \x01(\x04R\aversion\x12\x14\n" +
	"\x05error\x18\x06 \x01(\tR\x05error\"O\n" +
	"\x16ListDataSourcesRequest\x125\n" +
	"\x06caller\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\"H\n" +
	"\x0fListAppsRequest\x125\n" +
	"\x06caller\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\"Z\n" +
	"\rGetAppRequest\x12\x12\n" +
	"\x04name\x18\x01 \x01(\tR\x04name\x125\n" +
	"\x06caller\x18\x02 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\".\n" +
	"\x06Caller\x12\x12\n" +
	"\x04name\x18\x01 \x01(\tR\x04name\x12\x10\n" +
	"\x03oid\x18\x02 \x01(\tR\x03oid\"q\n" +
	"\x0eAppLogsRequest\x12\x12\n" +
	"\x04name\x18\x01 \x01(\tR\x04name\x12\x14\n" +
	"\x05since\x18\x02 \x01(\tR\x05since\x125\n" +
	"\x06caller\x18\x03 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\"s\n" +
	"\aLogLine\x12 \n" +
	"\ftime_unix_ms\x18\x01 \x01(\x03R\n" +
	"timeUnixMs\x12\x1a\n" +
	"\brevision\x18\x02 \x01(\tR\brevision\x12\x16\n" +
	"\x06stream\x18\x03 \x01(\tR\x06stream\x12\x12\n" +
	"\x04line\x18\x04 \x01(\tR\x04line\"<\n" +
	"\x04Logs\x124\n" +
	"\x05lines\x18\x01 \x03(\v2\x1e.shipelle.dashboard.v1.LogLineR\x05lines\"[\n" +
	"\x0eAppLoadRequest\x12\x12\n" +
	"\x04name\x18\x01 \x01(\tR\x04name\x125\n" +
	"\x06caller\x18\x02 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\"\x83\x01\n" +
	"\x06Metric\x12\x1d\n" +
	"\aaverage\x18\x01 \x01(\x01H\x00R\aaverage\x88\x01\x01\x12\x1d\n" +
	"\amaximum\x18\x02 \x01(\x01H\x01R\amaximum\x88\x01\x01\x12\x19\n" +
	"\x05total\x18\x03 \x01(\x01H\x02R\x05total\x88\x01\x01B\n" +
	"\n" +
	"\b_averageB\n" +
	"\n" +
	"\b_maximumB\b\n" +
	"\x06_total\"\xf3\x02\n" +
	"\x04Load\x129\n" +
	"\brequests\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.MetricR\brequests\x125\n" +
	"\x06errors\x18\x02 \x01(\v2\x1d.shipelle.dashboard.v1.MetricR\x06errors\x12>\n" +
	"\vresponse_ms\x18\x03 \x01(\v2\x1d.shipelle.dashboard.v1.MetricR\n" +
	"responseMs\x12<\n" +
	"\n" +
	"nano_cores\x18\x04 \x01(\v2\x1d.shipelle.dashboard.v1.MetricR\tnanoCores\x12@\n" +
	"\fmemory_bytes\x18\x05 \x01(\v2\x1d.shipelle.dashboard.v1.MetricR\vmemoryBytes\x129\n" +
	"\breplicas\x18\x06 \x01(\v2\x1d.shipelle.dashboard.v1.MetricR\breplicas\"\xab\x01\n" +
	"\n" +
	"ActRequest\x12\x10\n" +
	"\x03app\x18\x01 \x01(\tR\x03app\x12\x16\n" +
	"\x06action\x18\x02 \x01(\tR\x06action\x12\x10\n" +
	"\x03min\x18\x03 \x01(\x05R\x03min\x12\x10\n" +
	"\x03max\x18\x04 \x01(\x05R\x03max\x125\n" +
	"\x06caller\x18\x05 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\x12\x18\n" +
	"\aconfirm\x18\x06 \x01(\tR\aconfirm\"$\n" +
	"\bActReply\x12\x18\n" +
	"\aoutcome\x18\x01 \x01(\tR\aoutcome\"_\n" +
	"\x0eRefreshRequest\x12\x16\n" +
	"\x06reason\x18\x01 \x01(\tR\x06reason\x125\n" +
	"\x06caller\x18\x02 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\"G\n" +
	"\fRefreshReply\x12\x1d\n" +
	"\n" +
	"collect_id\x18\x01 \x01(\x04R\tcollectId\x12\x18\n" +
	"\astarted\x18\x02 \x01(\bR\astarted\"J\n" +
	"\fWatchRequest\x12(\n" +
	"\rsince_version\x18\x01 \x01(\x04H\x00R\fsinceVersion\x88\x01\x01B\x10\n" +
	"\x0e_since_version\"\xdb\x01\n" +
	"\x06Change\x12\x18\n" +
	"\aversion\x18\x01 \x01(\x04R\aversion\x12*\n" +
	"\x11collected_unix_ms\x18\x02 \x01(\x03R\x0fcollectedUnixMs\x12\x18\n" +
	"\achanged\x18\x03 \x03(\tR\achanged\x12\x18\n" +
	"\aremoved\x18\x04 \x03(\tR\aremoved\x12\x1c\n" +
	"\tsandboxes\x18\x05 \x01(\bR\tsandboxes\x12\x16\n" +
	"\x06resync\x18\x06 \x01(\bR\x06resync\x12!\n" +
	"\fdata_sources\x18\a \x01(\bR\vdataSources\"K\n" +
	"\x12GetSettingsRequest\x125\n" +
	"\x06caller\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\"\xe7\x02\n" +
	"\bSettings\x12\x1c\n" +
	"\teffective\x18\x01 \x01(\tR\teffective\x12!\n" +
	"\feffective_by\x18\x02 \x01(\tR\veffectiveBy\x12\x1f\n" +
	"\vuser_agents\x18\x03 \x01(\tR\n" +
	"userAgents\x12!\n" +
	"\fuser_updated\x18\x04 \x01(\tR\vuserUpdated\x12'\n" +
	"\x0fcompany_default\x18\x05 \x01(\tR\x0ecompanyDefault\x12(\n" +
	"\x10company_deny_all\x18\x06 \x01(\bR\x0ecompanyDenyAll\x12,\n" +
	"\x12company_updated_by\x18\a \x01(\tR\x10companyUpdatedBy\x12'\n" +
	"\x0fcompany_updated\x18\b \x01(\tR\x0ecompanyUpdated\x12\x14\n" +
	"\x05admin\x18\t \x01(\bR\x05admin\x12\x16\n" +
	"\x06admins\x18\n" +
	" \x01(\x05R\x06admins\"f\n" +
	"\x15SetUserSettingRequest\x125\n" +
	"\x06caller\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\x12\x16\n" +
	"\x06agents\x18\x02 \x01(\tR\x06agents\"\x95\x01\n" +
	"\x18SetCompanySettingRequest\x125\n" +
	"\x06caller\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\x12'\n" +
	"\x0fcompany_default\x18\x02 \x01(\tR\x0ecompanyDefault\x12\x19\n" +
	"\bdeny_all\x18\x03 \x01(\bR\adenyAll\"e\n" +
	"\x16GetSecretAccessRequest\x125\n" +
	"\x06caller\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\x12\x14\n" +
	"\x05scope\x18\x02 \x01(\tR\x05scope\"\xbf\x01\n" +
	"\fSecretAccess\x12\x14\n" +
	"\x05scope\x18\x01 \x01(\tR\x05scope\x12%\n" +
	"\x0eaccess_default\x18\x02 \x01(\tR\raccessDefault\x12#\n" +
	"\roperator_only\x18\x03 \x03(\tR\foperatorOnly\x12\x14\n" +
	"\x05names\x18\x04 \x03(\tR\x05names\x12\x1d\n" +
	"\n" +
	"updated_by\x18\x05 \x01(\tR\tupdatedBy\x12\x18\n" +
	"\aupdated\x18\x06 \x01(\tR\aupdated\"\xc3\x01\n" +
	"\x16SetSecretAccessRequest\x125\n" +
	"\x06caller\x18\x01 \x01(\v2\x1d.shipelle.dashboard.v1.CallerR\x06caller\x12\x14\n" +
	"\x05scope\x18\x02 \x01(\tR\x05scope\x12%\n" +
	"\x0eaccess_default\x18\x03 \x01(\tR\raccessDefault\x12#\n" +
	"\roperator_only\x18\x04 \x03(\tR\foperatorOnly\x12\x10\n" +
	"\x03all\x18\x05 \x03(\tR\x03all*\xa9\x01\n" +
	"\x0eDataSourceKind\x12 \n" +
	"\x1cDATA_SOURCE_KIND_UNSPECIFIED\x10\x00\x12\x1d\n" +
	"\x19DATA_SOURCE_KIND_POSTGRES\x10\x01\x12\x1a\n" +
	"\x16DATA_SOURCE_KIND_REDIS\x10\x02\x12\x1b\n" +
	"\x17DATA_SOURCE_KIND_BUCKET\x10\x03\x12\x1d\n" +
	"\x19DATA_SOURCE_KIND_DATA_SET\x10\x04*?\n" +
	"\x06Answer\x12\x16\n" +
	"\x12ANSWER_UNSPECIFIED\x10\x00\x12\x0e\n" +
	"\n" +
	"ANSWER_YES\x10\x01\x12\r\n" +
	"\tANSWER_NO\x10\x022\x98\t\n" +
	"\tDashboard\x12S\n" +
	"\bListApps\x12&.shipelle.dashboard.v1.ListAppsRequest\x1a\x1f.shipelle.dashboard.v1.Snapshot\x12P\n" +
	"\x06GetApp\x12$.shipelle.dashboard.v1.GetAppRequest\x1a .shipelle.dashboard.v1.AppDetail\x12d\n" +
	"\x0fListDataSources\x12-.shipelle.dashboard.v1.ListDataSourcesRequest\x1a\".shipelle.dashboard.v1.DataSources\x12M\n" +
	"\aAppLogs\x12%.shipelle.dashboard.v1.AppLogsRequest\x1a\x1b.shipelle.dashboard.v1.Logs\x12M\n" +
	"\aAppLoad\x12%.shipelle.dashboard.v1.AppLoadRequest\x1a\x1b.shipelle.dashboard.v1.Load\x12I\n" +
	"\x03Act\x12!.shipelle.dashboard.v1.ActRequest\x1a\x1f.shipelle.dashboard.v1.ActReply\x12U\n" +
	"\aRefresh\x12%.shipelle.dashboard.v1.RefreshRequest\x1a#.shipelle.dashboard.v1.RefreshReply\x12M\n" +
	"\x05Watch\x12#.shipelle.dashboard.v1.WatchRequest\x1a\x1d.shipelle.dashboard.v1.Change0\x01\x12Y\n" +
	"\vGetSettings\x12).shipelle.dashboard.v1.GetSettingsRequest\x1a\x1f.shipelle.dashboard.v1.Settings\x12_\n" +
	"\x0eSetUserSetting\x12,.shipelle.dashboard.v1.SetUserSettingRequest\x1a\x1f.shipelle.dashboard.v1.Settings\x12e\n" +
	"\x11SetCompanySetting\x12/.shipelle.dashboard.v1.SetCompanySettingRequest\x1a\x1f.shipelle.dashboard.v1.Settings\x12e\n" +
	"\x0fGetSecretAccess\x12-.shipelle.dashboard.v1.GetSecretAccessRequest\x1a#.shipelle.dashboard.v1.SecretAccess\x12e\n" +
	"\x0fSetSecretAccess\x12-.shipelle.dashboard.v1.SetSecretAccessRequest\x1a#.shipelle.dashboard.v1.SecretAccessB-Z+github.com/orbelle/shipelle/internal/dashpbb\x06proto3"

var (
	file_shipelle_dashboard_v1_dashboard_proto_rawDescOnce sync.Once
	file_shipelle_dashboard_v1_dashboard_proto_rawDescData []byte
)

func file_shipelle_dashboard_v1_dashboard_proto_rawDescGZIP() []byte {
	file_shipelle_dashboard_v1_dashboard_proto_rawDescOnce.Do(func() {
		file_shipelle_dashboard_v1_dashboard_proto_rawDescData = protoimpl.X.CompressGZIP(unsafe.Slice(unsafe.StringData(file_shipelle_dashboard_v1_dashboard_proto_rawDesc), len(file_shipelle_dashboard_v1_dashboard_proto_rawDesc)))
	})
	return file_shipelle_dashboard_v1_dashboard_proto_rawDescData
}

var file_shipelle_dashboard_v1_dashboard_proto_enumTypes = make([]protoimpl.EnumInfo, 2)
var file_shipelle_dashboard_v1_dashboard_proto_msgTypes = make([]protoimpl.MessageInfo, 36)
var file_shipelle_dashboard_v1_dashboard_proto_goTypes = []any{
	(DataSourceKind)(0),
	(Answer)(0),
	(*App)(nil),
	(*Revision)(nil),
	(*Port)(nil),
	(*Provisioning)(nil),
	(*AppDetail)(nil),
	(*Snapshot)(nil),
	(*Sandbox)(nil),
	(*UnreadSandboxGroup)(nil),
	(*Sandboxes)(nil),
	(*DataSource)(nil),
	(*DataSources)(nil),
	(*ListDataSourcesRequest)(nil),
	(*ListAppsRequest)(nil),
	(*GetAppRequest)(nil),
	(*Caller)(nil),
	(*AppLogsRequest)(nil),
	(*LogLine)(nil),
	(*Logs)(nil),
	(*AppLoadRequest)(nil),
	(*Metric)(nil),
	(*Load)(nil),
	(*ActRequest)(nil),
	(*ActReply)(nil),
	(*RefreshRequest)(nil),
	(*RefreshReply)(nil),
	(*WatchRequest)(nil),
	(*Change)(nil),
	(*GetSettingsRequest)(nil),
	(*Settings)(nil),
	(*SetUserSettingRequest)(nil),
	(*SetCompanySettingRequest)(nil),
	(*GetSecretAccessRequest)(nil),
	(*SecretAccess)(nil),
	(*SetSecretAccessRequest)(nil),
	nil,
	nil,
}
var file_shipelle_dashboard_v1_dashboard_proto_depIdxs = []int32{
	36,
	2,
	3,
	4,
	5,
	2,
	10,
	37,
	8,
	9,
	0,
	1,
	11,
	0,
	16,
	16,
	16,
	16,
	18,
	16,
	21,
	21,
	21,
	21,
	21,
	21,
	16,
	16,
	16,
	16,
	16,
	16,
	16,
	14,
	15,
	13,
	17,
	20,
	23,
	25,
	27,
	29,
	31,
	32,
	33,
	35,
	7,
	6,
	12,
	19,
	22,
	24,
	26,
	28,
	30,
	30,
	30,
	34,
	34,
	46,
	33,
	33,
	33,
	0,
}

func init() { file_shipelle_dashboard_v1_dashboard_proto_init() }
func file_shipelle_dashboard_v1_dashboard_proto_init() {
	if File_shipelle_dashboard_v1_dashboard_proto != nil {
		return
	}
	file_shipelle_dashboard_v1_dashboard_proto_msgTypes[19].OneofWrappers = []any{}
	file_shipelle_dashboard_v1_dashboard_proto_msgTypes[25].OneofWrappers = []any{}
	type x struct{}
	out := protoimpl.TypeBuilder{
		File: protoimpl.DescBuilder{
			GoPackagePath: reflect.TypeOf(x{}).PkgPath(),
			RawDescriptor: unsafe.Slice(unsafe.StringData(file_shipelle_dashboard_v1_dashboard_proto_rawDesc), len(file_shipelle_dashboard_v1_dashboard_proto_rawDesc)),
			NumEnums:      2,
			NumMessages:   36,
			NumExtensions: 0,
			NumServices:   1,
		},
		GoTypes:           file_shipelle_dashboard_v1_dashboard_proto_goTypes,
		DependencyIndexes: file_shipelle_dashboard_v1_dashboard_proto_depIdxs,
		EnumInfos:         file_shipelle_dashboard_v1_dashboard_proto_enumTypes,
		MessageInfos:      file_shipelle_dashboard_v1_dashboard_proto_msgTypes,
	}.Build()
	File_shipelle_dashboard_v1_dashboard_proto = out.File
	file_shipelle_dashboard_v1_dashboard_proto_goTypes = nil
	file_shipelle_dashboard_v1_dashboard_proto_depIdxs = nil
}
