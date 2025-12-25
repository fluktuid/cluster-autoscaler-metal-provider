package store

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"

	nodeCleaner "github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodeCleaner"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/server"
)

// NodeStore implements server.Store with in-memory storage.
type NodeStore struct {
	mu          sync.RWMutex
	groups      map[string]*NodeGroupHandler
	power       server.PowerAPI
	nodeCleaner nodeCleaner.NodeCleanerAPI
	nodeLister  nodeCleaner.NodeListerAPI
}

// NewNodeStore creates a new NodeStore with a power controller.
func NewNodeStore(power server.PowerAPI) *NodeStore {
	return &NodeStore{
		groups:      make(map[string]*NodeGroupHandler),
		power:       power,
		nodeCleaner: &nodeCleaner.NodeCleaner{},
		nodeLister:  &nodeCleaner.NodeLister{},
	}
}

// NewNodeStoreWithNodeCleaner creates a new NodeStore with a power controller and nodeCleaner.
func NewNodeStoreWithNodeCleaner(power server.PowerAPI, d nodeCleaner.NodeCleanerAPI) *NodeStore {
	return &NodeStore{
		groups:      make(map[string]*NodeGroupHandler),
		power:       power,
		nodeCleaner: d,
		nodeLister:  &nodeCleaner.NodeLister{},
	}
}

// NewNodeStoreWithNodeCleanerAndLister creates a new NodeStore with power controller, nodeCleaner, and node lister.
func NewNodeStoreWithNodeCleanerAndLister(power server.PowerAPI, d nodeCleaner.NodeCleanerAPI, lister nodeCleaner.NodeListerAPI) *NodeStore {
	if d == nil {
		d = &nodeCleaner.NodeCleaner{}
	}
	if lister == nil {
		lister = &nodeCleaner.NodeLister{}
	}
	return &NodeStore{
		groups:      make(map[string]*NodeGroupHandler),
		power:       power,
		nodeCleaner: d,
		nodeLister:  lister,
	}
}

// UpdateGroup updates an existing group or creates a new one.
// Preserves active nodes state for existing groups.
func (s *NodeStore) UpdateGroup(id string, devices []string, minSize, maxSize int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Validate and adjust sizes
	if minSize < 0 {
		minSize = 0
	}
	if maxSize <= 0 {
		maxSize = len(devices)
	}
	if maxSize > len(devices) {
		maxSize = len(devices)
	}
	if minSize > maxSize {
		minSize = maxSize
	}

	// Check if group exists and preserve active nodes
	existingNodes := make(map[string]bool)
	if existing, ok := s.groups[id]; ok {
		existing.mu.RLock()
		for node := range existing.nodes {
			existingNodes[node] = true
		}
		existing.mu.RUnlock()
	}

	// Create device set for quick lookup
	deviceSet := make(map[string]bool)
	for _, d := range devices {
		deviceSet[d] = true
	}

	// Only keep nodes that are still in the device list
	activeNodes := make(map[string]bool)
	for node := range existingNodes {
		if deviceSet[node] {
			activeNodes[node] = true
		}
	}

	s.groups[id] = &NodeGroupHandler{
		id:          id,
		devices:     devices,
		nodes:       activeNodes,
		power:       s.power,
		nodeCleaner: s.nodeCleaner,
		minSize:     minSize,
		maxSize:     maxSize,
	}

	log.Info().
		Str("group", id).
		Int("devices", len(devices)).
		Int("activeNodes", len(activeNodes)).
		Int("minSize", minSize).
		Int("maxSize", maxSize).
		Msg("updated node group")
}

// RemoveGroup removes a group from the store.
func (s *NodeStore) RemoveGroup(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.groups, id)
	log.Info().Str("group", id).Msg("removed node group")
}

// GroupIDs returns all registered group IDs.
func (s *NodeStore) GroupIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]string, 0, len(s.groups))
	for id := range s.groups {
		result = append(result, id)
	}
	return result
}

// RegisterGroup adds a node group to the store with min/max size settings.
func (s *NodeStore) RegisterGroup(id string, devices []string, minSize, maxSize int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Validate and adjust sizes
	if minSize < 0 {
		minSize = 0
	}
	if maxSize <= 0 {
		maxSize = len(devices)
	}
	if maxSize > len(devices) {
		maxSize = len(devices)
	}
	if minSize > maxSize {
		minSize = maxSize
	}

	s.groups[id] = &NodeGroupHandler{
		id:          id,
		devices:     devices,
		nodes:       make(map[string]bool),
		power:       s.power,
		nodeCleaner: s.nodeCleaner,
		minSize:     minSize,
		maxSize:     maxSize,
	}
	log.Info().
		Str("group", id).
		Int("devices", len(devices)).
		Int("minSize", minSize).
		Int("maxSize", maxSize).
		Strs("devices", devices).
		Msg("registered node group")
}

// NodeGroup returns a NodeGroup by ID.
func (s *NodeStore) NodeGroup(id string) (server.NodeGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ng, ok := s.groups[id]
	if !ok {
		log.Debug().Str("id", id).Msg("node group not found")
		return nil, fmt.Errorf("node group not found: %s", id)
	}
	log.Debug().Str("id", id).Int("size", ng.Size()).Int("minSize", ng.minSize).Int("maxSize", ng.maxSize).Msg("returning node group")
	return ng, nil
}

// NodeGroups returns all NodeGroups.
func (s *NodeStore) NodeGroups() []server.NodeGroup {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]server.NodeGroup, 0, len(s.groups))
	for _, ng := range s.groups {
		result = append(result, ng)
	}
	log.Debug().Int("count", len(result)).Msg("returning all node groups")
	return result
}

// NodeGroupForNode returns the NodeGroup for a given node.
// It also automatically tracks the node as active if found.
func (s *NodeStore) NodeGroupForNode(nodeName string) (server.NodeGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Try to find by active node
	for _, ng := range s.groups {
		if ng.hasNode(nodeName) {
			log.Debug().Str("node", nodeName).Str("group", ng.id).Msg("found node group by active node")
			return ng, nil
		}
	}

	// Try to match by device name suffix and track as active
	for _, ng := range s.groups {
		for _, device := range ng.devices {
			if strings.HasSuffix(nodeName, device) || device == nodeName {
				// Track this node as active
				ng.markActive(device)
				log.Debug().Str("node", nodeName).Str("group", ng.id).Str("device", device).Msg("found node group by device match, marked active")
				return ng, nil
			}
		}
	}

	log.Debug().Str("node", nodeName).Msg("node group not found for node")
	return nil, server.ErrNodeNotFound
}

// NodeGroupHandler implements server.NodeGroup.
type NodeGroupHandler struct {
	mu          sync.RWMutex
	id          string
	devices     []string        // all possible devices in this group
	nodes       map[string]bool // currently active nodes
	power       server.PowerAPI
	nodeCleaner nodeCleaner.NodeCleanerAPI
	minSize     int
	maxSize     int
}

// Id returns the unique identifier for this node group.
func (h *NodeGroupHandler) Id() string {
	return h.id
}

// Size returns the current number of active nodes.
func (h *NodeGroupHandler) Size() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.nodes)
}

// MinSize returns the minimum size for this group.
func (h *NodeGroupHandler) MinSize() int {
	return h.minSize
}

// MaxSize returns the maximum size for this group.
func (h *NodeGroupHandler) MaxSize() int {
	return h.maxSize
}

// Increase powers on additional devices.
func (h *NodeGroupHandler) Increase(ctx context.Context, count int) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Find devices that are not currently active
	var available []string
	for _, device := range h.devices {
		if !h.nodes[device] {
			available = append(available, device)
		}
	}

	if len(available) < count {
		return fmt.Errorf("not enough available devices: need %d, have %d", count, len(available))
	}

	// Power on the required number of devices
	for i := 0; i < count && i < len(available); i++ {
		device := available[i]
		log.Info().Str("group", h.id).Str("device", device).Msg("powering on device")

		if err := h.power.PowerOn(ctx, device); err != nil {
			log.Error().Err(err).Str("device", device).Msg("failed to power on device")
			return fmt.Errorf("failed to power on %s: %w", device, err)
		}

		h.nodes[device] = true
	}

	return nil
}

// Delete powers off specific nodes.
// It first drains and removes the node from the cluster before powering off.
// Returns error if draining fails - this is reported back to cluster-autoscaler.
func (h *NodeGroupHandler) Delete(ctx context.Context, nodes []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	log.Info().Str("group", h.id).Strs("nodes", nodes).Msg("Delete called for nodes")

	for _, node := range nodes {
		// Extract device name from node name
		device := h.extractDeviceName(node)
		if device == "" {
			log.Warn().Str("node", node).Strs("devices", h.devices).Msg("could not find device for node, available devices listed")
			continue
		}

		// Drain and remove the node from cluster before powering off
		log.Info().Str("group", h.id).Str("device", device).Str("node", node).Msg("calling DrainAndRemove for node")
		ok, err := h.nodeCleaner.DrainAndRemove(ctx, node)
		log.Info().Str("node", node).Bool("ok", ok).Err(err).Msg("DrainAndRemove returned")
		if err != nil {
			// Return error to cluster-autoscaler so it can retry later
			// The node has been uncordoned by the nodeCleaner
			log.Error().Err(err).Str("node", node).Msg("failed to drain node, reporting error to cluster-autoscaler")
			return fmt.Errorf("failed to drain and remove node %s: %w", node, err)
		}
		if !ok {
			// Draining not possible (e.g., missing permissions), skip this node
			// The node has been uncordoned by the nodeCleaner
			log.Warn().Str("node", node).Msg("drain and remove not possible (missing permissions), skipping node")
			continue
		}

		log.Info().Str("group", h.id).Str("device", device).Str("node", node).Msg("powering off device")

		if err := h.power.PowerOff(ctx, device); err != nil {
			log.Error().Err(err).Str("device", device).Msg("failed to power off device")
			return fmt.Errorf("failed to power off %s: %w", device, err)
		}

		delete(h.nodes, device)
		log.Info().Str("group", h.id).Str("device", device).Str("node", node).Msg("node successfully removed and device powered off")
	}

	return nil
}

// Nodes returns all active node names.
func (h *NodeGroupHandler) Nodes() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()

	result := make([]string, 0, len(h.nodes))
	for node := range h.nodes {
		result = append(result, node)
	}
	log.Debug().Str("group", h.id).Int("activeNodes", len(result)).Strs("nodes", result).Msg("returning active nodes")
	return result
}

// SyncNodes updates the active nodes list based on actual running nodes.
// This matches node names against configured devices using suffix matching.
func (h *NodeGroupHandler) SyncNodes(activeNodes []string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Clear current state
	h.nodes = make(map[string]bool)

	// Match active nodes to devices
	for _, nodeName := range activeNodes {
		for _, device := range h.devices {
			if device == nodeName || strings.HasSuffix(nodeName, device) {
				h.nodes[device] = true
				log.Debug().Str("group", h.id).Str("node", nodeName).Str("device", device).Msg("synced active node")
				break
			}
		}
	}

	log.Info().Str("group", h.id).Int("activeNodes", len(h.nodes)).Msg("synced nodes")
}

// hasNode checks if a node belongs to this group.
func (h *NodeGroupHandler) hasNode(nodeName string) bool {
	for node := range h.nodes {
		if node == nodeName || strings.HasSuffix(nodeName, node) {
			return true
		}
	}
	return false
}

// markActive marks a device as active in this group.
func (h *NodeGroupHandler) markActive(device string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.nodes[device] {
		h.nodes[device] = true
		log.Debug().Str("group", h.id).Str("device", device).Int("size", len(h.nodes)).Msg("marked device as active")
	}
}

// extractDeviceName finds the device name from a node name.
func (h *NodeGroupHandler) extractDeviceName(nodeName string) string {
	for _, device := range h.devices {
		if device == nodeName || strings.HasSuffix(nodeName, device) {
			return device
		}
	}
	return ""
}

// SyncWithCluster queries the Kubernetes cluster for existing nodes
// and updates all node groups to reflect which devices are currently active.
// This should be called at startup to ensure the store state matches reality.
func (s *NodeStore) SyncWithCluster(ctx context.Context) error {
	// Get all nodes from cluster
	clusterNodes, err := s.nodeLister.ListNodes(ctx)
	if err != nil {
		return fmt.Errorf("failed to list cluster nodes: %w", err)
	}

	log.Info().
		Int("clusterNodes", len(clusterNodes)).
		Strs("nodes", clusterNodes).
		Msg("discovered nodes in cluster")

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Sync each group with the cluster state
	for id, group := range s.groups {
		group.SyncNodes(clusterNodes)
		log.Info().
			Str("group", id).
			Int("activeNodes", group.Size()).
			Strs("active", group.Nodes()).
			Msg("synced group with cluster")
	}

	return nil
}

// SyncGroupWithCluster syncs a single group with the cluster state.
func (s *NodeStore) SyncGroupWithCluster(ctx context.Context, groupID string) error {
	clusterNodes, err := s.nodeLister.ListNodes(ctx)
	if err != nil {
		return fmt.Errorf("failed to list cluster nodes: %w", err)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	group, ok := s.groups[groupID]
	if !ok {
		return fmt.Errorf("group not found: %s", groupID)
	}

	group.SyncNodes(clusterNodes)
	log.Info().
		Str("group", groupID).
		Int("activeNodes", group.Size()).
		Strs("active", group.Nodes()).
		Msg("synced group with cluster")

	return nil
}
