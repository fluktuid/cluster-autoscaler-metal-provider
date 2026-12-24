package server_test

import (
	"context"
	"errors"
	"testing"

	drainer "github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodeCleaner"
	pb "github.com/tuxig/cluster-autoscaler-metal-provider/internal/protos"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/server"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

type powerRecorder struct{ on, off int }

func (p *powerRecorder) PowerOn(context.Context, string) error  { p.on++; return nil }
func (p *powerRecorder) PowerOff(context.Context, string) error { p.off++; return nil }

func TestIdentityValidationAndSyntheticDeletion(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-1"}})
	power := &powerRecorder{}
	s := store.NewNodeStoreWithNodeCleanerAndLister(power, &drainer.NoOpNodeCleaner{}, drainer.NewNodeLister(client))
	s.RegisterGroup("workers", []string{"worker-1", "worker-2"}, 0, 2)
	if err := s.SyncWithCluster(ctx); err != nil {
		t.Fatal(err)
	}
	api := server.NewCloudProviderServer(server.Config{}, s)

	_, err := api.NodeGroupNodes(ctx, &pb.NodeGroupNodesRequest{Id: "workers"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("missing providerID: %v", err)
	}
	_, err = api.NodeGroupIncreaseSize(ctx, &pb.NodeGroupIncreaseSizeRequest{Id: "workers", Delta: 1})
	if status.Code(err) != codes.FailedPrecondition || power.on != 0 {
		t.Fatalf("increase with invalid identity: %v, power calls %d", err, power.on)
	}
	_, err = api.NodeGroupDeleteNodes(ctx, &pb.NodeGroupDeleteNodesRequest{Id: "workers", Nodes: []*pb.ExternalGrpcNode{{Name: "worker-1"}}})
	if status.Code(err) != codes.FailedPrecondition || power.off != 0 {
		t.Fatalf("delete with invalid identity: %v, power calls %d", err, power.off)
	}

	node, err := client.CoreV1().Nodes().Get(ctx, "worker-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	node.Spec.ProviderID = "other"
	if _, err = client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	_, err = api.NodeGroupNodes(ctx, &pb.NodeGroupNodesRequest{Id: "workers"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("mismatched providerID: %v", err)
	}
	node.Spec.ProviderID = "worker-1"
	if _, err = client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	response, err := api.NodeGroupNodes(ctx, &pb.NodeGroupNodesRequest{Id: "workers"})
	if err != nil || len(response.GetInstances()) != 1 || response.GetInstances()[0].GetId() != node.Spec.ProviderID {
		t.Fatalf("valid identity: %v, response %v", err, response)
	}
	_, err = api.NodeGroupDeleteNodes(ctx, &pb.NodeGroupDeleteNodesRequest{Id: "workers", Nodes: []*pb.ExternalGrpcNode{{Name: "worker-1", Annotations: map[string]string{"k8s.io/cluster-autoscaler/fake-node-reason": "unregistered"}}}})
	if status.Code(err) != codes.FailedPrecondition || power.off != 0 {
		t.Fatalf("synthetic node deletion: %v, power calls %d", err, power.off)
	}

	client.PrependReactor("list", "nodes", func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("API unavailable") })
	_, err = api.NodeGroupDeleteNodes(ctx, &pb.NodeGroupDeleteNodesRequest{Id: "workers", Nodes: []*pb.ExternalGrpcNode{{Name: "worker-1"}}})
	if status.Code(err) != codes.FailedPrecondition || power.off != 0 {
		t.Fatalf("API unavailable: %v, power calls %d", err, power.off)
	}
}
