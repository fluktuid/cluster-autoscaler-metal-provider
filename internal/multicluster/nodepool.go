package multicluster

// Package multicluster provides coordination for managing multiple Kubernetes
// clusters sharing the same physical node pool.

import (
	"context"
	"fmt"
	"sync"

	"github.com/rs/zerolog/log"
)

// DeviceState tracks the current ownership state of a physical device.
type DeviceState struct {
	// Owner is the cluster name that currently owns this device. Empty if free.
	Owner string
	// Powered indicates whether the device is currently powered on.
	Powered bool
}

// NodePool manages ownership of physical devices across multiple clusters.
// It ensures that a device is only assigned to one cluster at a time and
// resolves contention using cluster priorities.
type NodePool struct {
	mu      sync.RWMutex
	devices map[string]*DeviceState // deviceName -> state
	// clusterPriorities maps cluster name to its static priority.
	clusterPriorities map[string]int
	// workloadScorer provides dynamic priority scores based on pending workloads.
	workloadScorer WorkloadScorer
}

// WorkloadScorer provides workload-based priority scores for clusters.
// Used as a tie-breaker when static cluster priorities are equal.
type WorkloadScorer interface {
	// Score returns a priority score for the given cluster based on its
	// pending workloads. Higher scores indicate more urgent need for nodes.
	Score(ctx context.Context, clusterName string) (int64, error)
}

// NewNodePool creates a new shared node pool.
func NewNodePool() *NodePool {
	return &NodePool{
		devices:           make(map[string]*DeviceState),
		clusterPriorities: make(map[string]int),
	}
}

// SetWorkloadScorer sets the workload scorer for priority tie-breaking.
func (p *NodePool) SetWorkloadScorer(scorer WorkloadScorer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.workloadScorer = scorer
}

// RegisterCluster registers a cluster with its static priority.
func (p *NodePool) RegisterCluster(name string, priority int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clusterPriorities[name] = priority
	log.Info().Str("cluster", name).Int("priority", priority).Msg("registered cluster in node pool")
}

// RegisterDevice registers a device in the shared pool.
func (p *NodePool) RegisterDevice(deviceName string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.devices[deviceName]; !exists {
		p.devices[deviceName] = &DeviceState{}
	}
}

// CanAllocate checks whether a cluster can allocate a specific device.
// Returns true if the device is free or owned by a lower-priority cluster.
// When static priorities are equal and a workload scorer is configured,
// the scorer is used as a tie-breaker.
func (p *NodePool) CanAllocate(ctx context.Context, clusterName, deviceName string) (bool, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	state, exists := p.devices[deviceName]
	if !exists {
		return false, fmt.Errorf("device %s not registered in node pool", deviceName)
	}

	// Device is free
	if state.Owner == "" {
		return true, nil
	}

	// Already owned by this cluster
	if state.Owner == clusterName {
		return true, nil
	}

	// Check priority
	requestingPriority := p.clusterPriorities[clusterName]
	ownerPriority := p.clusterPriorities[state.Owner]

	if requestingPriority > ownerPriority {
		return true, nil
	}

	if requestingPriority == ownerPriority && p.workloadScorer != nil {
		reqScore, err := p.workloadScorer.Score(ctx, clusterName)
		if err != nil {
			log.Warn().Err(err).Str("cluster", clusterName).Msg("failed to get workload score, denying allocation")
			return false, nil
		}
		ownerScore, err := p.workloadScorer.Score(ctx, state.Owner)
		if err != nil {
			log.Warn().Err(err).Str("cluster", state.Owner).Msg("failed to get owner workload score, denying allocation")
			return false, nil
		}
		if reqScore > ownerScore {
			return true, nil
		}
	}

	return false, nil
}

// Allocate assigns a device to a cluster. The caller must have checked
// CanAllocate first. Returns the previous owner (empty if device was free).
func (p *NodePool) Allocate(clusterName, deviceName string) string {
	p.mu.Lock()
	defer p.mu.Unlock()

	state, exists := p.devices[deviceName]
	if !exists {
		p.devices[deviceName] = &DeviceState{Owner: clusterName, Powered: true}
		return ""
	}

	previousOwner := state.Owner
	state.Owner = clusterName
	state.Powered = true

	log.Info().
		Str("device", deviceName).
		Str("cluster", clusterName).
		Str("previousOwner", previousOwner).
		Msg("device allocated to cluster")

	return previousOwner
}

// Release releases a device from a cluster, making it available again.
func (p *NodePool) Release(clusterName, deviceName string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	state, exists := p.devices[deviceName]
	if !exists {
		return
	}

	if state.Owner == clusterName {
		state.Owner = ""
		state.Powered = false
		log.Info().Str("device", deviceName).Str("cluster", clusterName).Msg("device released from cluster")
	}
}

// Owner returns the cluster that currently owns a device.
func (p *NodePool) Owner(deviceName string) string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if state, exists := p.devices[deviceName]; exists {
		return state.Owner
	}
	return ""
}

// FreeDevices returns all devices not currently assigned to any cluster.
func (p *NodePool) FreeDevices() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	var free []string
	for name, state := range p.devices {
		if state.Owner == "" {
			free = append(free, name)
		}
	}
	return free
}

// ClusterDevices returns all devices currently assigned to a cluster.
func (p *NodePool) ClusterDevices(clusterName string) []string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	var devices []string
	for name, state := range p.devices {
		if state.Owner == clusterName {
			devices = append(devices, name)
		}
	}
	return devices
}

// ClusterPriority returns the static priority for a cluster.
func (p *NodePool) ClusterPriority(clusterName string) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.clusterPriorities[clusterName]
}
