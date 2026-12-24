package bootstrap

import (
	"context"
	"crypto/tls"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

const (
	NodeLifecycleService_Bootstrap_FullMethodName = "/clusterautoscaler.bootstrap.v1.NodeLifecycle/Bootstrap"
	NodeLifecycleService_Reset_FullMethodName     = "/clusterautoscaler.bootstrap.v1.NodeLifecycle/Reset"
)

// GRPCConfig holds the gRPC bootstrap service connection settings.
type GRPCConfig struct {
	// Target is the gRPC server address, for example host:port.
	Target string
	// Insecure disables TLS for the bootstrap service connection.
	Insecure bool
	// Timeout applies to lifecycle RPCs when the caller has not set a deadline.
	Timeout time.Duration
}

// BootstrapRequest is sent to the external bootstrap lifecycle service.
type BootstrapRequest struct {
	ClusterName string `protobuf:"bytes,1,opt,name=cluster_name,json=clusterName,proto3" json:"clusterName,omitempty"`
	DeviceName  string `protobuf:"bytes,2,opt,name=device_name,json=deviceName,proto3" json:"deviceName,omitempty"`
}

func (m *BootstrapRequest) Reset()         { *m = BootstrapRequest{} }
func (m *BootstrapRequest) String() string { return fmt.Sprintf("BootstrapRequest{cluster=%q,device=%q}", m.ClusterName, m.DeviceName) }
func (*BootstrapRequest) ProtoMessage()    {}

// ResetRequest is sent to the external bootstrap lifecycle service.
type ResetRequest struct {
	ClusterName string `protobuf:"bytes,1,opt,name=cluster_name,json=clusterName,proto3" json:"clusterName,omitempty"`
	DeviceName  string `protobuf:"bytes,2,opt,name=device_name,json=deviceName,proto3" json:"deviceName,omitempty"`
}

func (m *ResetRequest) Reset()         { *m = ResetRequest{} }
func (m *ResetRequest) String() string { return fmt.Sprintf("ResetRequest{cluster=%q,device=%q}", m.ClusterName, m.DeviceName) }
func (*ResetRequest) ProtoMessage()    {}

// NodeLifecycleServiceClient is the client API for the bootstrap lifecycle service.
type NodeLifecycleServiceClient interface {
	Bootstrap(ctx context.Context, in *BootstrapRequest, opts ...grpc.CallOption) (*emptypb.Empty, error)
	Reset(ctx context.Context, in *ResetRequest, opts ...grpc.CallOption) (*emptypb.Empty, error)
}

type nodeLifecycleServiceClient struct {
	cc grpc.ClientConnInterface
}

// NewNodeLifecycleServiceClient creates a new lifecycle service client.
func NewNodeLifecycleServiceClient(cc grpc.ClientConnInterface) NodeLifecycleServiceClient {
	return &nodeLifecycleServiceClient{cc: cc}
}

func (c *nodeLifecycleServiceClient) Bootstrap(ctx context.Context, in *BootstrapRequest, opts ...grpc.CallOption) (*emptypb.Empty, error) {
	out := new(emptypb.Empty)
	err := c.cc.Invoke(ctx, NodeLifecycleService_Bootstrap_FullMethodName, in, out, opts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *nodeLifecycleServiceClient) Reset(ctx context.Context, in *ResetRequest, opts ...grpc.CallOption) (*emptypb.Empty, error) {
	out := new(emptypb.Empty)
	err := c.cc.Invoke(ctx, NodeLifecycleService_Reset_FullMethodName, in, out, opts...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// NodeLifecycleServiceServer is the server API for the bootstrap lifecycle service.
type NodeLifecycleServiceServer interface {
	Bootstrap(context.Context, *BootstrapRequest) (*emptypb.Empty, error)
	Reset(context.Context, *ResetRequest) (*emptypb.Empty, error)
}

// UnimplementedNodeLifecycleServiceServer can be embedded for forward compatibility.
type UnimplementedNodeLifecycleServiceServer struct{}

func (UnimplementedNodeLifecycleServiceServer) Bootstrap(context.Context, *BootstrapRequest) (*emptypb.Empty, error) {
	return nil, status.Error(codes.Unimplemented, "method Bootstrap not implemented")
}

func (UnimplementedNodeLifecycleServiceServer) Reset(context.Context, *ResetRequest) (*emptypb.Empty, error) {
	return nil, status.Error(codes.Unimplemented, "method Reset not implemented")
}

// RegisterNodeLifecycleServiceServer registers the lifecycle service implementation.
func RegisterNodeLifecycleServiceServer(s grpc.ServiceRegistrar, srv NodeLifecycleServiceServer) {
	s.RegisterService(&NodeLifecycleService_ServiceDesc, srv)
}

func _NodeLifecycleService_Bootstrap_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(BootstrapRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(NodeLifecycleServiceServer).Bootstrap(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: NodeLifecycleService_Bootstrap_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(NodeLifecycleServiceServer).Bootstrap(ctx, req.(*BootstrapRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func _NodeLifecycleService_Reset_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(ResetRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(NodeLifecycleServiceServer).Reset(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: NodeLifecycleService_Reset_FullMethodName,
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(NodeLifecycleServiceServer).Reset(ctx, req.(*ResetRequest))
	}
	return interceptor(ctx, in, info, handler)
}

// NodeLifecycleService_ServiceDesc describes the lifecycle gRPC service.
var NodeLifecycleService_ServiceDesc = grpc.ServiceDesc{
	ServiceName: "clusterautoscaler.bootstrap.v1.NodeLifecycle",
	HandlerType: (*NodeLifecycleServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "Bootstrap",
			Handler:    _NodeLifecycleService_Bootstrap_Handler,
		},
		{
			MethodName: "Reset",
			Handler:    _NodeLifecycleService_Reset_Handler,
		},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "internal/bootstrap/grpc.go",
}

// GRPC implements NodeLifecycleManager using gRPC.
type GRPC struct {
	cfg    GRPCConfig
	mu     sync.Mutex
	conn   *grpc.ClientConn
	client NodeLifecycleServiceClient
}

// NewGRPC creates a new gRPC-based lifecycle manager.
func NewGRPC(cfg GRPCConfig) *GRPC {
	return &GRPC{cfg: cfg}
}

func (g *GRPC) transportCredentials() grpc.DialOption {
	if g.cfg.Insecure {
		return grpc.WithTransportCredentials(insecure.NewCredentials())
	}
	return grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12}))
}

func (g *GRPC) ensureClient() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.client != nil {
		return nil
	}
	if g.cfg.Target == "" {
		return fmt.Errorf("bootstrap gRPC target is empty")
	}

	conn, err := grpc.NewClient(g.cfg.Target, g.transportCredentials())
	if err != nil {
		return fmt.Errorf("connect to bootstrap gRPC service %s: %w", g.cfg.Target, err)
	}

	g.conn = conn
	g.client = NewNodeLifecycleServiceClient(conn)
	return nil
}

func (g *GRPC) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	if g.cfg.Timeout <= 0 {
		return context.WithTimeout(ctx, 5*time.Minute)
	}
	return context.WithTimeout(ctx, g.cfg.Timeout)
}

// Bootstrap calls the external bootstrap gRPC service.
func (g *GRPC) Bootstrap(ctx context.Context, clusterName, deviceName string) error {
	if err := g.ensureClient(); err != nil {
		return err
	}
	ctx, cancel := g.withTimeout(ctx)
	defer cancel()

	_, err := g.client.Bootstrap(ctx, &BootstrapRequest{
		ClusterName: clusterName,
		DeviceName:  deviceName,
	})
	if err != nil {
		return fmt.Errorf("bootstrap gRPC call for cluster %s device %s: %w", clusterName, deviceName, err)
	}

	log.Info().Str("cluster", clusterName).Str("device", deviceName).Str("target", g.cfg.Target).Msg("bootstrap gRPC call completed")
	return nil
}

// Reset calls the external reset gRPC service.
func (g *GRPC) Reset(ctx context.Context, clusterName, deviceName string) error {
	if err := g.ensureClient(); err != nil {
		return err
	}
	ctx, cancel := g.withTimeout(ctx)
	defer cancel()

	_, err := g.client.Reset(ctx, &ResetRequest{
		ClusterName: clusterName,
		DeviceName:  deviceName,
	})
	if err != nil {
		return fmt.Errorf("reset gRPC call for cluster %s device %s: %w", clusterName, deviceName, err)
	}

	log.Info().Str("cluster", clusterName).Str("device", deviceName).Str("target", g.cfg.Target).Msg("reset gRPC call completed")
	return nil
}

// Close closes the underlying gRPC client connection.
func (g *GRPC) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.conn == nil {
		return nil
	}
	err := g.conn.Close()
	g.conn = nil
	g.client = nil
	return err
}