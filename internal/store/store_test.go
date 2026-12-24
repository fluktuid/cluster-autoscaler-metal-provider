package store

import (
	"context"
	"testing"

	drainer "github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodeCleaner"
)

// mockPowerAPI implements server.PowerAPI for testing.
type mockPowerAPI struct {
	onCalls  []string
	offCalls []string
}

func (m *mockPowerAPI) PowerOn(ctx context.Context, deviceName string) error {
	m.onCalls = append(m.onCalls, deviceName)
	return nil
}

func (m *mockPowerAPI) PowerOff(ctx context.Context, deviceName string) error {
	m.offCalls = append(m.offCalls, deviceName)
	return nil
}

func TestNodeStore_RegisterAndGet(t *testing.T) {
	power := &mockPowerAPI{}
	store := NewNodeStore(power)

	store.RegisterGroup("test-group", []string{"node-1", "node-2", "node-3"}, 1, 3)

	// Test NodeGroup
	ng, err := store.NodeGroup("test-group")
	if err != nil {
		t.Fatalf("NodeGroup() error = %v", err)
	}
	if ng.Id() != "test-group" {
		t.Errorf("NodeGroup().Id() = %v, want test-group", ng.Id())
	}

	// Test MinSize/MaxSize
	if ng.MinSize() != 1 {
		t.Errorf("NodeGroup().MinSize() = %v, want 1", ng.MinSize())
	}
	if ng.MaxSize() != 3 {
		t.Errorf("NodeGroup().MaxSize() = %v, want 3", ng.MaxSize())
	}

	// Test NodeGroups
	groups := store.NodeGroups()
	if len(groups) != 1 {
		t.Errorf("NodeGroups() = %d groups, want 1", len(groups))
	}

	// Test unknown group
	_, err = store.NodeGroup("unknown")
	if err == nil {
		t.Error("Expected error for unknown group")
	}
}

func TestNodeGroupHandler_IncreaseAndDelete(t *testing.T) {
	power := &mockPowerAPI{}
	// Use NoOpNodeCleaner to avoid Kubernetes client dependency in test
	noopCleaner := &drainer.NoOpNodeCleaner{}
	store := NewNodeStoreWithNodeCleaner(power, noopCleaner)

	store.RegisterGroup("test-group", []string{"node-1", "node-2", "node-3"}, 0, 3)

	ng, _ := store.NodeGroup("test-group")
	ctx := context.Background()

	// Initial size should be 0
	if ng.Size() != 0 {
		t.Errorf("Size() = %d, want 0", ng.Size())
	}

	// Increase by 2
	if err := ng.Increase(ctx, 2); err != nil {
		t.Fatalf("Increase() error = %v", err)
	}

	if ng.Size() != 2 {
		t.Errorf("Size() = %d, want 2", ng.Size())
	}

	if len(power.onCalls) != 2 {
		t.Errorf("PowerOn calls = %d, want 2", len(power.onCalls))
	}

	// Get active nodes
	nodes := ng.Nodes()
	if len(nodes) != 2 {
		t.Errorf("Nodes() = %d, want 2", len(nodes))
	}

	// Delete one node
	if err := ng.Delete(ctx, []string{nodes[0]}); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}

	if ng.Size() != 1 {
		t.Errorf("Size() = %d, want 1", ng.Size())
	}

	if len(power.offCalls) != 1 {
		t.Errorf("PowerOff calls = %d, want 1", len(power.offCalls))
	}
}

func TestNodeStore_NodeGroupForNode(t *testing.T) {
	power := &mockPowerAPI{}
	store := NewNodeStore(power)

	store.RegisterGroup("group-a", []string{"node-1", "node-2"}, 0, 2)
	store.RegisterGroup("group-b", []string{"node-3", "node-4"}, 0, 2)

	tests := []struct {
		name      string
		nodeName  string
		wantGroup string
		wantErr   bool
	}{
		{"direct match", "node-1", "group-a", false},
		{"suffix match", "cluster-node-3", "group-b", false},
		{"unknown node", "unknown", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ng, err := store.NodeGroupForNode(tt.nodeName)
			if (err != nil) != tt.wantErr {
				t.Errorf("NodeGroupForNode() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && ng.Id() != tt.wantGroup {
				t.Errorf("NodeGroupForNode() = %v, want %v", ng.Id(), tt.wantGroup)
			}
		})
	}
}

func TestNodeGroupHandler_IncreaseBeyondCapacity(t *testing.T) {
	power := &mockPowerAPI{}
	store := NewNodeStore(power)

	store.RegisterGroup("small-group", []string{"node-1", "node-2"}, 0, 2)

	ng, _ := store.NodeGroup("small-group")
	ctx := context.Background()

	// Try to increase beyond capacity
	if err := ng.Increase(ctx, 5); err == nil {
		t.Error("Expected error when increasing beyond capacity")
	}
}

// mockNodeLister implements drainer.NodeListerAPI for testing.
type mockNodeLister struct {
	nodes []string
}

func (m *mockNodeLister) ListNodes(ctx context.Context) ([]string, error) {
	return m.nodes, nil
}

func (m *mockNodeLister) ListReadyNodes(ctx context.Context) ([]string, error) {
	return m.nodes, nil
}

func TestNodeStore_SyncWithCluster(t *testing.T) {
	power := &mockPowerAPI{}
	lister := &mockNodeLister{
		nodes: []string{"cluster-node-1", "cluster-node-2", "other-host"},
	}

	s := NewNodeStoreWithNodeCleanerAndLister(power, nil, lister)
	s.RegisterGroup("group-a", []string{"node-1", "node-2", "node-3"}, 0, 3)
	s.RegisterGroup("group-b", []string{"other-host", "different"}, 0, 2)

	ctx := context.Background()

	// Initially, all groups should be empty
	ng, _ := s.NodeGroup("group-a")
	if ng.Size() != 0 {
		t.Errorf("Initial size = %d, want 0", ng.Size())
	}

	// Sync with cluster
	if err := s.SyncWithCluster(ctx); err != nil {
		t.Fatalf("SyncWithCluster() error = %v", err)
	}

	// group-a should have 2 active nodes (node-1 and node-2 match cluster-node-1 and cluster-node-2 by suffix)
	ng, _ = s.NodeGroup("group-a")
	if ng.Size() != 2 {
		t.Errorf("After sync group-a size = %d, want 2", ng.Size())
	}

	// group-b should have 1 active node (other-host matches directly)
	ngB, _ := s.NodeGroup("group-b")
	if ngB.Size() != 1 {
		t.Errorf("After sync group-b size = %d, want 1", ngB.Size())
	}
}

func TestNodeGroupHandler_SyncNodes(t *testing.T) {
	power := &mockPowerAPI{}
	s := NewNodeStore(power)

	s.RegisterGroup("test", []string{"node-a", "node-b", "node-c"}, 0, 3)
	ng, _ := s.NodeGroup("test")

	// Manually access the handler for direct testing
	handler := ng.(*NodeGroupHandler)

	// Initially empty
	if len(handler.Nodes()) != 0 {
		t.Error("Expected empty nodes initially")
	}

	// Sync with some cluster nodes
	handler.SyncNodes([]string{"prefix-node-a", "node-b"})

	nodes := handler.Nodes()
	if len(nodes) != 2 {
		t.Errorf("After sync, nodes = %d, want 2", len(nodes))
	}

	// Re-sync with different nodes
	handler.SyncNodes([]string{"node-c"})
	nodes = handler.Nodes()
	if len(nodes) != 1 {
		t.Errorf("After re-sync, nodes = %d, want 1", len(nodes))
	}
}
