package server

import (
	"context"
	"fmt"
)

// Store is the interface for managing node groups.
type Store interface {
	// NodeGroup returns a NodeGroup by ID.
	NodeGroup(id string) (NodeGroup, error)
	// NodeGroups returns all NodeGroups.
	NodeGroups() []NodeGroup
	// NodeGroupForNode returns the NodeGroup for a given node.
	NodeGroupForNode(nodeName string) (NodeGroup, error)
	// SyncWithCluster updates the store state from the Kubernetes cluster (e.g. which nodes are active).
	// Called by Refresh and at startup so NodeGroupTargetSize/NodeGroupNodes stay accurate.
	SyncWithCluster(ctx context.Context) error
}

// NodeGroup represents a group of nodes that can scale together.
type NodeGroup interface {
	// Id returns the unique identifier for this node group.
	Id() string
	// Size returns the current number of nodes in this group.
	Size() int
	// MinSize returns the minimum size for this group.
	MinSize() int
	// MaxSize returns the maximum size for this group.
	MaxSize() int
	// Increase adds nodes to this group.
	Increase(ctx context.Context, count int) error
	// Delete removes specific nodes from this group.
	Delete(ctx context.Context, nodes []string) error
	// Nodes returns the names of all nodes in this group.
	Nodes() []string
	// SyncNodes updates the active nodes list based on actual running nodes.
	SyncNodes(activeNodes []string)
}

// PowerAPI is the interface for power management operations.
type PowerAPI interface {
	// PowerOn powers on a device.
	PowerOn(ctx context.Context, deviceName string) error
	// PowerOff powers off a device.
	PowerOff(ctx context.Context, deviceName string) error
}

// ErrNodeNotFound is returned when a node is not found.
var ErrNodeNotFound = fmt.Errorf("node not found")
