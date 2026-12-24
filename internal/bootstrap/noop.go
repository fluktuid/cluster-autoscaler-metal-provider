package bootstrap

import "context"

// NoOp is a NodeLifecycleManager that does nothing.
// Used for single-cluster mode or when no bootstrap/reset is needed.
type NoOp struct{}

func (n *NoOp) Bootstrap(ctx context.Context, clusterName, deviceName string) error {
	return nil
}

func (n *NoOp) Reset(ctx context.Context, clusterName, deviceName string) error {
	return nil
}
