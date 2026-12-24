package bootstrap

// Package bootstrap provides interfaces and implementations for node lifecycle
// management when nodes join or leave clusters.

import "context"

// NodeLifecycleManager handles bootstrapping nodes into clusters and resetting
// them when they leave. Implementations may use webhooks, SSH commands, or
// other mechanisms to prepare nodes for a specific cluster.
type NodeLifecycleManager interface {
	// Bootstrap prepares a node to join a specific cluster.
	// This is called after the device is powered on but before the node is
	// expected to appear in the cluster.
	Bootstrap(ctx context.Context, clusterName, deviceName string) error

	// Reset removes a node from a specific cluster.
	// This is called before the device is powered off or reassigned to
	// another cluster.
	Reset(ctx context.Context, clusterName, deviceName string) error
}
