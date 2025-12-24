package nodemanager

import (
	"context"
)

// PowerAPI is the interface for power management operations.
// This mirrors server.PowerAPI to avoid circular imports.
type PowerAPI interface {
	// PowerOn powers on a device.
	PowerOn(ctx context.Context, deviceName string) error
	// PowerOff powers off a device.
	PowerOff(ctx context.Context, deviceName string) error
}

// TrackedRegistry wraps a Registry and tracks desired PoE states.
type TrackedRegistry struct {
	*Registry
	checker *PoEStateChecker
}

// Ensure TrackedRegistry implements PowerAPI
var _ PowerAPI = (*TrackedRegistry)(nil)

// NewTrackedRegistry creates a new TrackedRegistry that tracks PoE states.
func NewTrackedRegistry(registry *Registry, checker *PoEStateChecker) *TrackedRegistry {
	return &TrackedRegistry{
		Registry: registry,
		checker:  checker,
	}
}

// PowerOn turns on a device and tracks the desired state.
func (r *TrackedRegistry) PowerOn(ctx context.Context, deviceName string) error {
	err := r.Registry.PowerOn(ctx, deviceName)
	if err == nil && r.checker != nil {
		// Track the desired state as "on" (PoE enabled)
		r.checker.SetDesiredState(deviceName, true)
	}
	return err
}

// PowerOff turns off a device and tracks the desired state.
func (r *TrackedRegistry) PowerOff(ctx context.Context, deviceName string) error {
	err := r.Registry.PowerOff(ctx, deviceName)
	if err == nil && r.checker != nil {
		// Track the desired state as "off" (PoE disabled)
		r.checker.SetDesiredState(deviceName, false)
	}
	return err
}
