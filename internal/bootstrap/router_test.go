package bootstrap

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"
)

type lifecycleRecorder struct {
	bootstrapCalls [][2]string
	resetCalls     [][2]string
}

func (r *lifecycleRecorder) Bootstrap(_ context.Context, clusterName, deviceName string) error {
	r.bootstrapCalls = append(r.bootstrapCalls, [2]string{clusterName, deviceName})
	return nil
}

func (r *lifecycleRecorder) Reset(_ context.Context, clusterName, deviceName string) error {
	r.resetCalls = append(r.resetCalls, [2]string{clusterName, deviceName})
	return nil
}

func TestRouterRoutesByCluster(t *testing.T) {
	router := NewRouter(nil)
	prod := &lifecycleRecorder{}
	staging := &lifecycleRecorder{}
	router.Register("prod", prod)
	router.Register("staging", staging)

	ctx := context.Background()
	if err := router.Bootstrap(ctx, "prod", "node-a"); err != nil {
		t.Fatalf("bootstrap failed: %v", err)
	}
	if err := router.Reset(ctx, "staging", "node-b"); err != nil {
		t.Fatalf("reset failed: %v", err)
	}

	if len(prod.bootstrapCalls) != 1 || prod.bootstrapCalls[0] != [2]string{"prod", "node-a"} {
		t.Fatalf("unexpected prod bootstrap calls: %#v", prod.bootstrapCalls)
	}
	if len(staging.resetCalls) != 1 || staging.resetCalls[0] != [2]string{"staging", "node-b"} {
		t.Fatalf("unexpected staging reset calls: %#v", staging.resetCalls)
	}
}

type testLifecycleService struct {
	UnimplementedNodeLifecycleServiceServer
	bootstrapCalls [][2]string
	resetCalls     [][2]string
}

func (s *testLifecycleService) Bootstrap(_ context.Context, req *BootstrapRequest) (*emptypb.Empty, error) {
	s.bootstrapCalls = append(s.bootstrapCalls, [2]string{req.ClusterName, req.DeviceName})
	return &emptypb.Empty{}, nil
}

func (s *testLifecycleService) Reset(_ context.Context, req *ResetRequest) (*emptypb.Empty, error) {
	s.resetCalls = append(s.resetCalls, [2]string{req.ClusterName, req.DeviceName})
	return &emptypb.Empty{}, nil
}

func TestNodeLifecycleServiceGRPCRoundTrip(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	service := &testLifecycleService{}
	RegisterNodeLifecycleServiceServer(server, service)

	go func() {
		_ = server.Serve(listener)
	}()
	defer server.Stop()

	ctx := context.Background()
	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}
	defer conn.Close()

	client := NewNodeLifecycleServiceClient(conn)
	if _, err := client.Bootstrap(ctx, &BootstrapRequest{ClusterName: "prod", DeviceName: "node-a"}); err != nil {
		t.Fatalf("bootstrap rpc failed: %v", err)
	}
	if _, err := client.Reset(ctx, &ResetRequest{ClusterName: "staging", DeviceName: "node-b"}); err != nil {
		t.Fatalf("reset rpc failed: %v", err)
	}

	if len(service.bootstrapCalls) != 1 || service.bootstrapCalls[0] != [2]string{"prod", "node-a"} {
		t.Fatalf("unexpected bootstrap calls: %#v", service.bootstrapCalls)
	}
	if len(service.resetCalls) != 1 || service.resetCalls[0] != [2]string{"staging", "node-b"} {
		t.Fatalf("unexpected reset calls: %#v", service.resetCalls)
	}
}
