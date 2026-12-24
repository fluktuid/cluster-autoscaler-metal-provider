package drainer

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/k8s"
)

// NewInCluster creates a new NodeCleaner using in-cluster configuration.
func NewInCluster(config Config) (*NodeCleaner, error) {
	client, err := k8s.NewInClusterClient()
	if err != nil {
		return nil, err
	}
	return New(client, config), nil
}

// NewFromKubeconfig creates a new NodeCleaner from a kubeconfig file.
func NewFromKubeconfig(kubeconfigPath string, config Config) (*NodeCleaner, error) {
	client, err := k8s.NewClientFromKubeconfig(kubeconfigPath)
	if err != nil {
		return nil, err
	}
	return New(client, config), nil
}

// NodeCleanerAPI defines the interface for draining operations.
// This can be used for dependency injection and testing.
// Methods return (success bool, err error):
// - (true, nil): operation completed successfully
// - (false, nil): operation was not possible (e.g., no permissions) but not fatal
// - (false, err): operation failed with an error
type NodeCleanerAPI interface {
	// DrainAndRemove drains a node and removes it from the cluster.
	// Returns (false, nil) if draining is not possible due to permissions.
	DrainAndRemove(ctx context.Context, nodeName string) (bool, error)
	// Drain only drains the node without removing it.
	// Returns (false, nil) if draining is not possible due to permissions.
	Drain(ctx context.Context, nodeName string) (bool, error)
	// Remove removes a node from the cluster without draining.
	// Returns (false, nil) if removal is not possible due to permissions.
	Remove(ctx context.Context, nodeName string) (bool, error)
}

// Ensure NodeCleaner implements NodeCleanerAPI
var _ NodeCleanerAPI = (*NodeCleaner)(nil)

// NoOpNodeCleaner is a drainer that does nothing.
// Useful for testing or when running outside a cluster.
type NoOpNodeCleaner struct{}

// DrainAndRemove does nothing and returns success.
func (n *NoOpNodeCleaner) DrainAndRemove(ctx context.Context, nodeName string) (bool, error) {
	log.Warn().Str("node", nodeName).Msg("NoOpNodeCleaner.DrainAndRemove called - node will NOT be drained or removed from cluster")
	return true, nil
}

// Drain does nothing and returns success.
func (n *NoOpNodeCleaner) Drain(ctx context.Context, nodeName string) (bool, error) {
	log.Warn().Str("node", nodeName).Msg("NoOpNodeCleaner.Drain called - node will NOT be drained")
	return true, nil
}

// Remove does nothing and returns success.
func (n *NoOpNodeCleaner) Remove(ctx context.Context, nodeName string) (bool, error) {
	log.Warn().Str("node", nodeName).Msg("NoOpNodeCleaner.Remove called - node will NOT be removed from cluster")
	return true, nil
}

// Ensure NoOpNodeCleaner implements NodeCleanerAPI
var _ NodeCleanerAPI = (*NoOpNodeCleaner)(nil)

// NodeLister provides methods for listing cluster nodes.
type NodeLister struct {
	client kubernetes.Interface
}

// NewNodeLister creates a NodeLister from an existing Kubernetes client.
func NewNodeLister(client kubernetes.Interface) *NodeLister {
	return &NodeLister{client: client}
}

// NewNodeListerInCluster creates a NodeLister using in-cluster configuration.
func NewNodeListerInCluster() (*NodeLister, error) {
	client, err := k8s.NewInClusterClient()
	if err != nil {
		return nil, err
	}
	return NewNodeLister(client), nil
}

// NewNodeListerFromKubeconfig creates a NodeLister from a kubeconfig file.
func NewNodeListerFromKubeconfig(kubeconfigPath string) (*NodeLister, error) {
	client, err := k8s.NewClientFromKubeconfig(kubeconfigPath)
	if err != nil {
		return nil, err
	}
	return NewNodeLister(client), nil
}

// ListNodeObjects returns nodes including their provider IDs for identity validation.
func (l *NodeLister) ListNodeObjects(ctx context.Context) ([]corev1.Node, error) {
	if l.client == nil {
		return nil, fmt.Errorf("Kubernetes node client is unavailable")
	}
	nodes, err := l.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return nodes.Items, nil
}

// DeleteNodeWithUID removes only the drained node instance, never a replacement
// that happened to register with the same name.
func (l *NodeLister) DeleteNodeWithUID(ctx context.Context, name string, uid types.UID) error {
	if l.client == nil || uid == "" {
		return fmt.Errorf("node client and UID are required")
	}
	return l.client.CoreV1().Nodes().Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
}

// ListNodes returns all node names currently in the cluster.
func (l *NodeLister) ListNodes(ctx context.Context) ([]string, error) {
	nodes, err := l.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		names = append(names, node.Name)
	}
	return names, nil
}

// ListReadyNodes returns all ready node names currently in the cluster.
func (l *NodeLister) ListReadyNodes(ctx context.Context) ([]string, error) {
	nodes, err := l.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		// Check if node is ready
		for _, condition := range node.Status.Conditions {
			if condition.Type == "Ready" && condition.Status == "True" {
				names = append(names, node.Name)
				break
			}
		}
	}
	return names, nil
}

// NodeListerAPI defines the interface for listing cluster nodes.
type NodeListerAPI interface {
	ListNodes(ctx context.Context) ([]string, error)
	ListReadyNodes(ctx context.Context) ([]string, error)
}

// Ensure NodeLister implements NodeListerAPI
var _ NodeListerAPI = (*NodeLister)(nil)

// NoOpNodeLister is a node lister that returns empty lists.
// Useful for testing or when running outside a cluster.
type NoOpNodeLister struct{}

// ListNodes returns an empty list.
func (n *NoOpNodeLister) ListNodes(ctx context.Context) ([]string, error) {
	return []string{}, nil
}

// ListReadyNodes returns an empty list.
func (n *NoOpNodeLister) ListReadyNodes(ctx context.Context) ([]string, error) {
	return []string{}, nil
}

// Ensure NoOpNodeLister implements NodeListerAPI
var _ NodeListerAPI = (*NoOpNodeLister)(nil)
