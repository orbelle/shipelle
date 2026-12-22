package dashback

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/orbelle/shipelle/internal/dashpb"
)

const protoFile = "shipelle/dashboard/v1/dashboard.proto"

func TestProtoGenerated(t *testing.T) {
	c := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{ImportPaths: []string{filepath.Join("..", "..", "proto")}})}
	files, err := c.Compile(context.Background(), protoFile)
	if err != nil {
		t.Fatal(err)
	}
	want := protodesc.ToFileDescriptorProto(files[0])
	got := protodesc.ToFileDescriptorProto(dashpb.File_shipelle_dashboard_v1_dashboard_proto)
	for _, fd := range []*descriptorpb.FileDescriptorProto{want, got} {
		fd.SourceCodeInfo = nil
	}
	if !proto.Equal(want, got) {
		t.Fatalf("internal/dashpb is stale against proto/%s: run scripts/gen-proto.sh\nproto: %v\ngenerated: %v", protoFile, want, got)
	}
	svc := files[0].Services().ByName("Dashboard")
	desc := dashpb.Dashboard_ServiceDesc
	var methods []string
	for _, m := range desc.Methods {
		methods = append(methods, m.MethodName)
	}
	for _, s := range desc.Streams {
		methods = append(methods, s.StreamName)
	}
	if svc == nil || svc.Methods().Len() != len(methods) || desc.ServiceName != "shipelle.dashboard.v1.Dashboard" {
		t.Fatalf("the generated gRPC service %s has %v, the proto %v", desc.ServiceName, methods, svc)
	}
	for i := 0; i < svc.Methods().Len(); i++ {
		name := string(svc.Methods().Get(i).Name())
		found := false
		for _, m := range methods {
			found = found || m == name
		}
		if !found {
			t.Errorf("the generated gRPC service has no %s", name)
		}
	}
	var _ grpc.ServiceDesc = dashpb.Dashboard_ServiceDesc
}

func TestGeneratedCodeHasNoComments(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("..", "dashpb", "*.go"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no generated files: %v", err)
	}
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if l := strings.TrimSpace(line); strings.HasPrefix(l, "//") && !strings.HasPrefix(l, "//go:") {
				t.Errorf("%s:%d carries a comment: %s", n, i+1, l)
			}
		}
	}
}
