package server

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	pb "github.com/tuxig/cluster-autoscaler-metal-provider/internal/protos"
)

// CloudProviderServer implements the externalgrpc.CloudProvider gRPC service.
type CloudProviderServer struct {
	pb.UnimplementedCloudProviderServer
	config Config
	store  Store
}

// NewCloudProviderServer creates a new CloudProviderServer.
func NewCloudProviderServer(config Config, store Store) *CloudProviderServer {
	return &CloudProviderServer{
		config: config,
		store:  store,
	}
}

// NodeGroups returns all node groups managed by this cloud provider.
func (s *CloudProviderServer) NodeGroups(ctx context.Context, req *pb.NodeGroupsRequest) (*pb.NodeGroupsResponse, error) {
	log.Debug().Msg("NodeGroups called")

	nodeGroups := s.store.NodeGroups()
	result := make([]*pb.NodeGroup, 0, len(nodeGroups))

	for _, ng := range nodeGroups {
		result = append(result, &pb.NodeGroup{
			Id:      ng.Id(),
			MinSize: int32(ng.MinSize()),
			MaxSize: int32(ng.MaxSize()),
		})
	}

	log.Debug().Int("count", len(result)).Msg("NodeGroups response")
	return &pb.NodeGroupsResponse{
		NodeGroups: result,
	}, nil
}

// NodeGroupForNode returns the node group for the given node.
func (s *CloudProviderServer) NodeGroupForNode(ctx context.Context, req *pb.NodeGroupForNodeRequest) (*pb.NodeGroupForNodeResponse, error) {
	node := req.GetNode()
	nodeName := ""
	if node != nil {
		nodeName = node.GetName()
	}
	log.Debug().Str("node", nodeName).Msg("NodeGroupForNode called")

	ng, err := s.store.NodeGroupForNode(nodeName)
	if err != nil {
		if err == ErrNodeNotFound {
			return &pb.NodeGroupForNodeResponse{
				NodeGroup: nil,
			}, nil
		}
		return nil, status.Errorf(codes.Internal, "failed to find node group: %v", err)
	}

	return &pb.NodeGroupForNodeResponse{
		NodeGroup: &pb.NodeGroup{
			Id:      ng.Id(),
			MinSize: int32(ng.MinSize()),
			MaxSize: int32(ng.MaxSize()),
		},
	}, nil
}

// NodeGroupTargetSize returns the target size of a node group.
func (s *CloudProviderServer) NodeGroupTargetSize(ctx context.Context, req *pb.NodeGroupTargetSizeRequest) (*pb.NodeGroupTargetSizeResponse, error) {
	log.Debug().Str("id", req.GetId()).Msg("NodeGroupTargetSize called")

	ng, err := s.store.NodeGroup(req.GetId())
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "node group not found: %v", err)
	}

	size := ng.Size()
	log.Debug().Str("id", req.GetId()).Int("targetSize", size).Msg("NodeGroupTargetSize response")
	return &pb.NodeGroupTargetSizeResponse{
		TargetSize: int32(size),
	}, nil
}

// NodeGroupIncreaseSize increases the size of a node group.
func (s *CloudProviderServer) NodeGroupIncreaseSize(ctx context.Context, req *pb.NodeGroupIncreaseSizeRequest) (*pb.NodeGroupIncreaseSizeResponse, error) {
	log.Info().Str("id", req.GetId()).Int32("delta", req.GetDelta()).Msg("NodeGroupIncreaseSize called")

	ng, err := s.store.NodeGroup(req.GetId())
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "node group not found: %v", err)
	}

	if err := s.store.ValidateNodeGroupIdentities(ctx, req.GetId()); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "node identity validation failed: %v", err)
	}
	if err := ng.Increase(ctx, int(req.GetDelta())); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to increase node group: %v", err)
	}

	return &pb.NodeGroupIncreaseSizeResponse{}, nil
}

// NodeGroupDeleteNodes deletes nodes from a node group.
func (s *CloudProviderServer) NodeGroupDeleteNodes(ctx context.Context, req *pb.NodeGroupDeleteNodesRequest) (*pb.NodeGroupDeleteNodesResponse, error) {
	log.Info().Str("id", req.GetId()).Msg("NodeGroupDeleteNodes called")

	ng, err := s.store.NodeGroup(req.GetId())
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "node group not found: %v", err)
	}

	// A fake node is a cloud instance, not proof that a Kubernetes node with
	// the same name is absent. Never drain it as though it were a real node.
	for _, n := range req.GetNodes() {
		if n != nil && n.GetAnnotations()["k8s.io/cluster-autoscaler/fake-node-reason"] != "" {
			return nil, status.Errorf(codes.FailedPrecondition, "refusing to delete synthetic node %q; verify its Kubernetes and power state manually", n.GetName())
		}
	}
	if err := s.store.ValidateNodeGroupIdentities(ctx, req.GetId()); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "node identity validation failed: %v", err)
	}

	// Convert ExternalGrpcNode to node names
	nodes := make([]string, 0, len(req.GetNodes()))
	for _, n := range req.GetNodes() {
		if n != nil {
			nodes = append(nodes, n.GetName())
		}
	}

	if err := ng.Delete(ctx, nodes); err != nil {
		return nil, status.Errorf(codes.Internal, "failed to delete nodes: %v", err)
	}

	return &pb.NodeGroupDeleteNodesResponse{}, nil
}

// NodeGroupNodes returns all nodes in a node group.
func (s *CloudProviderServer) NodeGroupNodes(ctx context.Context, req *pb.NodeGroupNodesRequest) (*pb.NodeGroupNodesResponse, error) {
	log.Debug().Str("id", req.GetId()).Msg("NodeGroupNodes called")

	ng, err := s.store.NodeGroup(req.GetId())
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "node group not found: %v", err)
	}

	if err := s.store.ValidateNodeGroupIdentities(ctx, req.GetId()); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "node identity validation failed: %v", err)
	}
	nodes := ng.Nodes()
	instances := make([]*pb.Instance, 0, len(nodes))
	for _, node := range nodes {
		instances = append(instances, &pb.Instance{
			Id: node,
			Status: &pb.InstanceStatus{
				InstanceState: pb.InstanceStatus_instanceRunning,
			},
		})
	}

	log.Debug().Str("id", req.GetId()).Int("instanceCount", len(instances)).Msg("NodeGroupNodes response")
	return &pb.NodeGroupNodesResponse{
		Instances: instances,
	}, nil
}

// NodeGroupTemplateNodeInfo returns template info for creating new nodes.
// This provides the cluster-autoscaler with information about what a new node
// in this group would look like (capacity, labels, etc.)
func (s *CloudProviderServer) NodeGroupTemplateNodeInfo(ctx context.Context, req *pb.NodeGroupTemplateNodeInfoRequest) (*pb.NodeGroupTemplateNodeInfoResponse, error) {
	groupID := req.GetId()
	log.Debug().Str("id", groupID).Msg("NodeGroupTemplateNodeInfo called")

	// Verify the node group exists
	ng, err := s.store.NodeGroup(groupID)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "node group not found: %s", groupID)
	}

	// Get the group configuration
	groupConfig, hasGroupConfig := s.config.NodeGroups[groupID]

	// Build the template node using configuration
	templateNode := s.buildTemplateNode(groupID, groupConfig, hasGroupConfig, "")

	log.Debug().Str("id", groupID).Str("templateName", templateNode.Name).Int("minSize", ng.MinSize()).Int("maxSize", ng.MaxSize()).Msg("NodeGroupTemplateNodeInfo response")
	return &pb.NodeGroupTemplateNodeInfoResponse{
		NodeInfo: templateNode,
	}, nil
}

// buildTemplateNode creates a template node for the cluster-autoscaler.
// If instanceName is provided and has a specific config, it uses that; otherwise uses group defaults.
func (s *CloudProviderServer) buildTemplateNode(groupID string, groupConfig NodeGroupConfig, hasGroupConfig bool, instanceName string) *corev1.Node {
	// Default values
	defaultLabels := map[string]string{
		"node.kubernetes.io/instance-type":                             "cluster-autoscaler-metal-provider",
		"topology.kubernetes.io/zone":                                  "default",
		"topology.kubernetes.io/region":                                "local",
		"cluster-autoscaler-metal-provider.tuxig.github.com/nodegroup": groupID,
	}
	defaultCapacity := ResourceConfig{
		CPU:              "4",
		Memory:           "8Gi",
		Pods:             "110",
		EphemeralStorage: "100Gi",
	}
	defaultAllocatable := ResourceConfig{
		CPU:              "3800m",
		Memory:           "7Gi",
		Pods:             "110",
		EphemeralStorage: "95Gi",
	}
	defaultArch := "arm64"
	defaultOS := "linux"

	// Determine which template config to use
	var templateConfig NodeTemplateConfig
	templateName := fmt.Sprintf("%s-template", groupID)

	if hasGroupConfig {
		// Check if there's an instance-specific config
		if instanceName != "" {
			if instanceConfig, ok := groupConfig.Instances[instanceName]; ok {
				templateConfig = instanceConfig
				templateName = fmt.Sprintf("%s-template", instanceName)
			} else {
				// Fall back to group template
				templateConfig = groupConfig.Template
			}
		} else {
			// Use group template
			templateConfig = groupConfig.Template
		}
	}

	// Build labels (merge defaults with configured)
	labels := make(map[string]string)
	for k, v := range defaultLabels {
		labels[k] = v
	}
	for k, v := range templateConfig.Labels {
		labels[k] = v
	}

	// Build capacity
	capacity := s.buildResourceList(templateConfig.Capacity, defaultCapacity)

	// Build allocatable (use capacity as default if not specified)
	allocatableDefault := defaultAllocatable
	if templateConfig.Capacity.HasResources() && !templateConfig.Allocatable.HasResources() {
		// If capacity is configured but allocatable isn't, use capacity as allocatable default
		allocatableDefault = templateConfig.Capacity
	}
	allocatable := s.buildResourceList(templateConfig.Allocatable, allocatableDefault)

	// Determine architecture and OS
	arch := defaultArch
	if templateConfig.Architecture != "" {
		arch = templateConfig.Architecture
	}
	osys := defaultOS
	if templateConfig.OperatingSystem != "" {
		osys = templateConfig.OperatingSystem
	}

	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   templateName,
			Labels: labels,
		},
		Spec: corev1.NodeSpec{},
		Status: corev1.NodeStatus{
			Capacity:    capacity,
			Allocatable: allocatable,
			Conditions: []corev1.NodeCondition{
				{
					Type:   corev1.NodeReady,
					Status: corev1.ConditionTrue,
				},
			},
			NodeInfo: corev1.NodeSystemInfo{
				Architecture:    arch,
				OperatingSystem: osys,
			},
		},
	}
}

// buildResourceList creates a ResourceList from config, using defaults where not specified.
func (s *CloudProviderServer) buildResourceList(config ResourceConfig, defaults ResourceConfig) corev1.ResourceList {
	result := corev1.ResourceList{}

	cpu := defaults.CPU
	if config.CPU != "" {
		cpu = config.CPU
	}
	if cpu != "" {
		result[corev1.ResourceCPU] = resource.MustParse(cpu)
	}

	memory := defaults.Memory
	if config.Memory != "" {
		memory = config.Memory
	}
	if memory != "" {
		result[corev1.ResourceMemory] = resource.MustParse(memory)
	}

	pods := defaults.Pods
	if config.Pods != "" {
		pods = config.Pods
	}
	if pods != "" {
		result[corev1.ResourcePods] = resource.MustParse(pods)
	}

	ephemeralStorage := defaults.EphemeralStorage
	if config.EphemeralStorage != "" {
		ephemeralStorage = config.EphemeralStorage
	}
	if ephemeralStorage != "" {
		result[corev1.ResourceEphemeralStorage] = resource.MustParse(ephemeralStorage)
	}

	return result
}

// Cleanup cleans up resources.
func (s *CloudProviderServer) Cleanup(ctx context.Context, req *pb.CleanupRequest) (*pb.CleanupResponse, error) {
	log.Debug().Msg("Cleanup called")
	return &pb.CleanupResponse{}, nil
}

// Refresh refreshes the provider state.
func (s *CloudProviderServer) Refresh(ctx context.Context, req *pb.RefreshRequest) (*pb.RefreshResponse, error) {
	log.Debug().Msg("Refresh called")
	return &pb.RefreshResponse{}, nil
}

// GPULabel returns the GPU label for the cloud provider.
func (s *CloudProviderServer) GPULabel(ctx context.Context, req *pb.GPULabelRequest) (*pb.GPULabelResponse, error) {
	log.Debug().Msg("GPULabel called")
	return &pb.GPULabelResponse{
		Label: "",
	}, nil
}

// PricingNodePrice returns the price of a node.
func (s *CloudProviderServer) PricingNodePrice(ctx context.Context, req *pb.PricingNodePriceRequest) (*pb.PricingNodePriceResponse, error) {
	log.Debug().Msg("PricingNodePrice called")
	return &pb.PricingNodePriceResponse{
		Price: 0.0,
	}, nil
}

// PricingPodPrice returns the price of a pod.
func (s *CloudProviderServer) PricingPodPrice(ctx context.Context, req *pb.PricingPodPriceRequest) (*pb.PricingPodPriceResponse, error) {
	log.Debug().Msg("PricingPodPrice called")
	return &pb.PricingPodPriceResponse{
		Price: 0.0,
	}, nil
}

// NodeGroupGetOptions returns options for a node group.
func (s *CloudProviderServer) NodeGroupGetOptions(ctx context.Context, req *pb.NodeGroupAutoscalingOptionsRequest) (*pb.NodeGroupAutoscalingOptionsResponse, error) {
	log.Debug().Str("id", req.GetId()).Msg("NodeGroupGetOptions called")
	return &pb.NodeGroupAutoscalingOptionsResponse{}, nil
}

// NodeGroupDecreaseTargetSize decreases the target size of a node group.
func (s *CloudProviderServer) NodeGroupDecreaseTargetSize(ctx context.Context, req *pb.NodeGroupDecreaseTargetSizeRequest) (*pb.NodeGroupDecreaseTargetSizeResponse, error) {
	log.Info().Str("id", req.GetId()).Int32("delta", req.GetDelta()).Msg("NodeGroupDecreaseTargetSize called")
	return &pb.NodeGroupDecreaseTargetSizeResponse{}, nil
}
