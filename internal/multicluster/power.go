package multicluster

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/bootstrap"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/server"
)

// PowerAPI wraps a base PowerAPI with node pool management and bootstrap
// lifecycle hooks. It ensures devices are properly allocated in the shared
// pool, bootstrapped for the target cluster, and reset when released.
type PowerAPI struct {
	inner       server.PowerAPI
	pool        *NodePool
	lifecycle   bootstrap.NodeLifecycleManager
	clusterName string
}

// NewPowerAPI creates a new multi-cluster-aware PowerAPI for a specific cluster.
func NewPowerAPI(inner server.PowerAPI, pool *NodePool, lifecycle bootstrap.NodeLifecycleManager, clusterName string) *PowerAPI {
	return &PowerAPI{
		inner:       inner,
		pool:        pool,
		lifecycle:   lifecycle,
		clusterName: clusterName,
	}
}

// PowerOn allocates a device to this cluster, handles preemption if needed,
// powers on the device, and bootstraps it for this cluster.
func (m *PowerAPI) PowerOn(ctx context.Context, deviceName string) error {
	// Check if this cluster can allocate the device
	canAlloc, err := m.pool.CanAllocate(ctx, m.clusterName, deviceName)
	if err != nil {
		return fmt.Errorf("check allocation for %s: %w", deviceName, err)
	}
	if !canAlloc {
		owner := m.pool.Owner(deviceName)
		return fmt.Errorf("device %s is owned by cluster %s with higher priority", deviceName, owner)
	}

	// If device is owned by another cluster, reset it first (preemption)
	previousOwner := m.pool.Owner(deviceName)
	if previousOwner != "" && previousOwner != m.clusterName {
		log.Info().
			Str("device", deviceName).
			Str("previousOwner", previousOwner).
			Str("newOwner", m.clusterName).
			Msg("preempting device from lower-priority cluster")

		if err := m.lifecycle.Reset(ctx, previousOwner, deviceName); err != nil {
			return fmt.Errorf("reset device %s from cluster %s: %w", deviceName, previousOwner, err)
		}
		// Power off before re-bootstrapping
		if err := m.inner.PowerOff(ctx, deviceName); err != nil {
			log.Warn().Err(err).Str("device", deviceName).Msg("failed to power off during preemption, continuing")
		}
	}

	// Allocate to this cluster
	m.pool.Allocate(m.clusterName, deviceName)

	// Power on the device
	if err := m.inner.PowerOn(ctx, deviceName); err != nil {
		m.pool.Release(m.clusterName, deviceName)
		return fmt.Errorf("power on %s: %w", deviceName, err)
	}

	// Bootstrap for this cluster
	if err := m.lifecycle.Bootstrap(ctx, m.clusterName, deviceName); err != nil {
		log.Error().Err(err).Str("device", deviceName).Str("cluster", m.clusterName).Msg("bootstrap failed, rolling back")
		_ = m.inner.PowerOff(ctx, deviceName)
		m.pool.Release(m.clusterName, deviceName)
		return fmt.Errorf("bootstrap %s for cluster %s: %w", deviceName, m.clusterName, err)
	}

	log.Info().
		Str("device", deviceName).
		Str("cluster", m.clusterName).
		Msg("device powered on and bootstrapped")

	return nil
}

// PowerOff resets the device from this cluster, releases it from the pool,
// and powers it off.
func (m *PowerAPI) PowerOff(ctx context.Context, deviceName string) error {
	// Reset from this cluster
	if err := m.lifecycle.Reset(ctx, m.clusterName, deviceName); err != nil {
		log.Warn().Err(err).Str("device", deviceName).Str("cluster", m.clusterName).Msg("reset failed during power off")
	}

	// Release from pool
	m.pool.Release(m.clusterName, deviceName)

	// Power off
	if err := m.inner.PowerOff(ctx, deviceName); err != nil {
		return fmt.Errorf("power off %s: %w", deviceName, err)
	}

	return nil
}
