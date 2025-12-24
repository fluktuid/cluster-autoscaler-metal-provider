package server

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/tuxig/cluster-autoscaler-metal-provider/internal/protos"
)

// LeaderChecker provides methods to check leader status and get leader address.
type LeaderChecker interface {
	// IsLeader returns true if this instance is the leader.
	IsLeader() bool
	// GetLeaderAddress returns the address of the current leader.
	// Returns empty string if unknown.
	GetLeaderAddress() string
	// HasLeader returns true if there is a known leader with a valid address.
	HasLeader() bool
}

// ProxyCloudProviderServer wraps CloudProviderServer and forwards requests to leader if not leader.
type ProxyCloudProviderServer struct {
	pb.UnimplementedCloudProviderServer

	// local is the local CloudProviderServer that handles requests when leader
	local *CloudProviderServer

	// leaderChecker checks if this instance is the leader
	leaderChecker LeaderChecker

	// leaderConn is the gRPC connection to the leader
	leaderConn   *grpc.ClientConn
	leaderClient pb.CloudProviderClient
	leaderAddr   string
	connMu       sync.RWMutex
}

// NewProxyCloudProviderServer creates a new proxy server.
func NewProxyCloudProviderServer(local *CloudProviderServer, leaderChecker LeaderChecker) *ProxyCloudProviderServer {
	return &ProxyCloudProviderServer{
		local:         local,
		leaderChecker: leaderChecker,
	}
}

// getLeaderClient returns a gRPC client to the leader, creating connection if needed.
func (p *ProxyCloudProviderServer) getLeaderClient() (pb.CloudProviderClient, error) {
	leaderAddr := p.leaderChecker.GetLeaderAddress()
	if leaderAddr == "" {
		return nil, status.Error(codes.Unavailable, "leader address unknown")
	}

	p.connMu.RLock()
	if p.leaderClient != nil && p.leaderAddr == leaderAddr {
		client := p.leaderClient
		p.connMu.RUnlock()
		return client, nil
	}
	p.connMu.RUnlock()

	// Need to create or update connection
	p.connMu.Lock()
	defer p.connMu.Unlock()

	// Double-check after acquiring write lock
	if p.leaderClient != nil && p.leaderAddr == leaderAddr {
		return p.leaderClient, nil
	}

	// Close old connection if exists
	if p.leaderConn != nil {
		p.leaderConn.Close()
	}

	// Create new connection to leader
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := grpc.DialContext(ctx, leaderAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "failed to connect to leader at %s: %v", leaderAddr, err)
	}

	p.leaderConn = conn
	p.leaderClient = pb.NewCloudProviderClient(conn)
	p.leaderAddr = leaderAddr

	log.Info().Str("leaderAddr", leaderAddr).Msg("connected to leader")
	return p.leaderClient, nil
}

// Close closes the connection to the leader.
func (p *ProxyCloudProviderServer) Close() {
	p.connMu.Lock()
	defer p.connMu.Unlock()
	if p.leaderConn != nil {
		p.leaderConn.Close()
		p.leaderConn = nil
		p.leaderClient = nil
		p.leaderAddr = ""
	}
}

// ResetLeaderConnection closes the current leader connection.
// This should be called when the leader is lost to force reconnection.
func (p *ProxyCloudProviderServer) ResetLeaderConnection() {
	p.connMu.Lock()
	defer p.connMu.Unlock()
	if p.leaderConn != nil {
		log.Info().Str("oldLeaderAddr", p.leaderAddr).Msg("resetting leader connection")
		p.leaderConn.Close()
		p.leaderConn = nil
		p.leaderClient = nil
		p.leaderAddr = ""
	}
}

// forwardOrHandle forwards the request to leader if not leader, otherwise handles locally.
func (p *ProxyCloudProviderServer) forwardOrHandle(
	ctx context.Context,
	methodName string,
	localHandler func() (interface{}, error),
	forwardHandler func(pb.CloudProviderClient) (interface{}, error),
) (interface{}, error) {
	if p.leaderChecker.IsLeader() {
		return localHandler()
	}

	// Check if we have a leader before attempting to forward
	if !p.leaderChecker.HasLeader() {
		log.Warn().Str("method", methodName).Msg("no leader available, cannot forward request")
		return nil, status.Error(codes.Unavailable, "no leader available")
	}

	log.Debug().Str("method", methodName).Msg("forwarding request to leader")

	client, err := p.getLeaderClient()
	if err != nil {
		// If connection failed, try to reset and get new leader address
		p.ResetLeaderConnection()
		return nil, err
	}

	result, err := forwardHandler(client)
	if err != nil {
		// If the forward failed with Unavailable, reset connection for next attempt
		if st, ok := status.FromError(err); ok && st.Code() == codes.Unavailable {
			log.Warn().Err(err).Str("method", methodName).Msg("leader unavailable, resetting connection")
			p.ResetLeaderConnection()
		}
		return nil, err
	}

	return result, nil
}

// NodeGroups returns all node groups managed by this cloud provider.
func (p *ProxyCloudProviderServer) NodeGroups(ctx context.Context, req *pb.NodeGroupsRequest) (*pb.NodeGroupsResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroups",
		func() (interface{}, error) { return p.local.NodeGroups(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroups(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupsResponse), nil
}

// NodeGroupForNode returns the node group for the given node.
func (p *ProxyCloudProviderServer) NodeGroupForNode(ctx context.Context, req *pb.NodeGroupForNodeRequest) (*pb.NodeGroupForNodeResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupForNode",
		func() (interface{}, error) { return p.local.NodeGroupForNode(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupForNode(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupForNodeResponse), nil
}

// NodeGroupTargetSize returns the target size of a node group.
func (p *ProxyCloudProviderServer) NodeGroupTargetSize(ctx context.Context, req *pb.NodeGroupTargetSizeRequest) (*pb.NodeGroupTargetSizeResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupTargetSize",
		func() (interface{}, error) { return p.local.NodeGroupTargetSize(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupTargetSize(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupTargetSizeResponse), nil
}

// NodeGroupIncreaseSize increases the size of a node group.
func (p *ProxyCloudProviderServer) NodeGroupIncreaseSize(ctx context.Context, req *pb.NodeGroupIncreaseSizeRequest) (*pb.NodeGroupIncreaseSizeResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupIncreaseSize",
		func() (interface{}, error) { return p.local.NodeGroupIncreaseSize(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupIncreaseSize(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupIncreaseSizeResponse), nil
}

// NodeGroupDeleteNodes deletes nodes from a node group.
func (p *ProxyCloudProviderServer) NodeGroupDeleteNodes(ctx context.Context, req *pb.NodeGroupDeleteNodesRequest) (*pb.NodeGroupDeleteNodesResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupDeleteNodes",
		func() (interface{}, error) { return p.local.NodeGroupDeleteNodes(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupDeleteNodes(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupDeleteNodesResponse), nil
}

// NodeGroupNodes returns all nodes in a node group.
func (p *ProxyCloudProviderServer) NodeGroupNodes(ctx context.Context, req *pb.NodeGroupNodesRequest) (*pb.NodeGroupNodesResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupNodes",
		func() (interface{}, error) { return p.local.NodeGroupNodes(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupNodes(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupNodesResponse), nil
}

// NodeGroupTemplateNodeInfo returns template info for creating new nodes.
func (p *ProxyCloudProviderServer) NodeGroupTemplateNodeInfo(ctx context.Context, req *pb.NodeGroupTemplateNodeInfoRequest) (*pb.NodeGroupTemplateNodeInfoResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupTemplateNodeInfo",
		func() (interface{}, error) { return p.local.NodeGroupTemplateNodeInfo(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupTemplateNodeInfo(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupTemplateNodeInfoResponse), nil
}

// Cleanup cleans up resources.
func (p *ProxyCloudProviderServer) Cleanup(ctx context.Context, req *pb.CleanupRequest) (*pb.CleanupResponse, error) {
	result, err := p.forwardOrHandle(ctx, "Cleanup",
		func() (interface{}, error) { return p.local.Cleanup(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.Cleanup(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.CleanupResponse), nil
}

// Refresh refreshes the provider state.
func (p *ProxyCloudProviderServer) Refresh(ctx context.Context, req *pb.RefreshRequest) (*pb.RefreshResponse, error) {
	result, err := p.forwardOrHandle(ctx, "Refresh",
		func() (interface{}, error) { return p.local.Refresh(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.Refresh(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.RefreshResponse), nil
}

// GPULabel returns the GPU label for the cloud provider.
func (p *ProxyCloudProviderServer) GPULabel(ctx context.Context, req *pb.GPULabelRequest) (*pb.GPULabelResponse, error) {
	result, err := p.forwardOrHandle(ctx, "GPULabel",
		func() (interface{}, error) { return p.local.GPULabel(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.GPULabel(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.GPULabelResponse), nil
}

// PricingNodePrice returns the price of a node.
func (p *ProxyCloudProviderServer) PricingNodePrice(ctx context.Context, req *pb.PricingNodePriceRequest) (*pb.PricingNodePriceResponse, error) {
	result, err := p.forwardOrHandle(ctx, "PricingNodePrice",
		func() (interface{}, error) { return p.local.PricingNodePrice(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.PricingNodePrice(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.PricingNodePriceResponse), nil
}

// PricingPodPrice returns the price of a pod.
func (p *ProxyCloudProviderServer) PricingPodPrice(ctx context.Context, req *pb.PricingPodPriceRequest) (*pb.PricingPodPriceResponse, error) {
	result, err := p.forwardOrHandle(ctx, "PricingPodPrice",
		func() (interface{}, error) { return p.local.PricingPodPrice(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.PricingPodPrice(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.PricingPodPriceResponse), nil
}

// NodeGroupGetOptions returns options for a node group.
func (p *ProxyCloudProviderServer) NodeGroupGetOptions(ctx context.Context, req *pb.NodeGroupAutoscalingOptionsRequest) (*pb.NodeGroupAutoscalingOptionsResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupGetOptions",
		func() (interface{}, error) { return p.local.NodeGroupGetOptions(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupGetOptions(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupAutoscalingOptionsResponse), nil
}

// NodeGroupDecreaseTargetSize decreases the target size of a node group.
func (p *ProxyCloudProviderServer) NodeGroupDecreaseTargetSize(ctx context.Context, req *pb.NodeGroupDecreaseTargetSizeRequest) (*pb.NodeGroupDecreaseTargetSizeResponse, error) {
	result, err := p.forwardOrHandle(ctx, "NodeGroupDecreaseTargetSize",
		func() (interface{}, error) { return p.local.NodeGroupDecreaseTargetSize(ctx, req) },
		func(c pb.CloudProviderClient) (interface{}, error) { return c.NodeGroupDecreaseTargetSize(ctx, req) },
	)
	if err != nil {
		return nil, err
	}
	return result.(*pb.NodeGroupDecreaseTargetSizeResponse), nil
}
