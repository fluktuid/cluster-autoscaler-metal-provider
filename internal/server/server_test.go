package server

import (
	"context"
	"errors"
	"testing"

	pb "github.com/tuxig/cluster-autoscaler-metal-provider/internal/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
)

// mockNodeGroup implements NodeGroup for tests.
type mockNodeGroup struct {
	id      string
	size    int
	minSize int
	maxSize int
	nodes   []string
}

func (m *mockNodeGroup) Id() string                                    { return m.id }
func (m *mockNodeGroup) Size() int                                     { return m.size }
func (m *mockNodeGroup) MinSize() int                                  { return m.minSize }
func (m *mockNodeGroup) MaxSize() int                                  { return m.maxSize }
func (m *mockNodeGroup) Nodes() []string                               { return m.nodes }
func (m *mockNodeGroup) SyncNodes(activeNodes []string)                 {}
func (m *mockNodeGroup) Increase(ctx context.Context, count int) error { return nil }
func (m *mockNodeGroup) Delete(ctx context.Context, nodes []string) error {
	return nil
}

// mockStore implements Store for tests.
type mockStore struct {
	groups       map[string]NodeGroup
	nodeToGroup  map[string]string
	syncCalled   bool
	syncErr      error
	groupForNode NodeGroup
	groupForErr  error
}

func newMockStore() *mockStore {
	return &mockStore{
		groups:      make(map[string]NodeGroup),
		nodeToGroup: make(map[string]string),
	}
}

func (m *mockStore) NodeGroup(id string) (NodeGroup, error) {
	ng, ok := m.groups[id]
	if !ok {
		return nil, errors.New("node group not found: " + id)
	}
	return ng, nil
}

func (m *mockStore) NodeGroups() []NodeGroup {
	var out []NodeGroup
	for _, ng := range m.groups {
		out = append(out, ng)
	}
	return out
}

func (m *mockStore) NodeGroupForNode(nodeName string) (NodeGroup, error) {
	if m.groupForErr != nil {
		return nil, m.groupForErr
	}
	if m.groupForNode != nil {
		return m.groupForNode, nil
	}
	if gid, ok := m.nodeToGroup[nodeName]; ok {
		return m.groups[gid], nil
	}
	return nil, ErrNodeNotFound
}

func (m *mockStore) SyncWithCluster(ctx context.Context) error {
	m.syncCalled = true
	return m.syncErr
}

func TestCloudProviderServer_NodeGroupForNode_NotFound(t *testing.T) {
	store := newMockStore()
	store.groupForNode = nil
	store.groupForErr = nil
	// NodeGroupForNode returns ErrNodeNotFound when node not in nodeToGroup
	srv := NewCloudProviderServer(Config{}, store)
	ctx := context.Background()

	resp, err := srv.NodeGroupForNode(ctx, &pb.NodeGroupForNodeRequest{
		Node: &pb.ExternalGrpcNode{Name: "unknown-node"},
	})
	if err != nil {
		t.Fatalf("NodeGroupForNode error = %v", err)
	}
	if resp.GetNodeGroup() != nil {
		t.Errorf("expected nil NodeGroup for unknown node, got %v", resp.GetNodeGroup())
	}
}

func TestCloudProviderServer_NodeGroupTargetSize_NotFound(t *testing.T) {
	store := newMockStore()
	srv := NewCloudProviderServer(Config{}, store)
	ctx := context.Background()

	_, err := srv.NodeGroupTargetSize(ctx, &pb.NodeGroupTargetSizeRequest{Id: "missing-group"})
	if err == nil {
		t.Fatal("expected error for unknown group")
	}
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.NotFound {
		t.Errorf("expected NotFound, got %v", err)
	}
}

func TestCloudProviderServer_Refresh_CallsSyncWithCluster(t *testing.T) {
	store := newMockStore()
	srv := NewCloudProviderServer(Config{}, store)
	ctx := context.Background()

	_, err := srv.Refresh(ctx, &pb.RefreshRequest{})
	if err != nil {
		t.Fatalf("Refresh error = %v", err)
	}
	if !store.syncCalled {
		t.Error("Refresh did not call SyncWithCluster")
	}
}

func TestCloudProviderServer_NodeGroupTemplateNodeInfo_Defaults(t *testing.T) {
	store := newMockStore()
	store.groups["my-group"] = &mockNodeGroup{id: "my-group", minSize: 0, maxSize: 5}
	cfg := Config{
		NodeGroups: map[string]NodeGroupConfig{},
	}
	srv := NewCloudProviderServer(cfg, store)
	ctx := context.Background()

	resp, err := srv.NodeGroupTemplateNodeInfo(ctx, &pb.NodeGroupTemplateNodeInfoRequest{Id: "my-group"})
	if err != nil {
		t.Fatalf("NodeGroupTemplateNodeInfo error = %v", err)
	}
	ni := resp.GetNodeInfo()
	if ni == nil {
		t.Fatal("expected NodeInfo")
	}
	if ni.GetName() != "my-group-template" {
		t.Errorf("template name = %q, want my-group-template", ni.GetName())
	}
	// Default capacity
	if ni.Status.Capacity == nil {
		t.Fatal("expected default capacity")
	}
	if q, ok := ni.Status.Capacity[corev1.ResourceCPU]; !ok || q.String() != "4" {
		t.Errorf("default CPU capacity: got %v", ni.Status.Capacity)
	}
}
