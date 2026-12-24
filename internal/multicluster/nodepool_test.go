package multicluster

import (
	"context"
	"testing"
)

func TestNodePool_AllocateAndRelease(t *testing.T) {
	pool := NewNodePool()
	pool.RegisterCluster("prod", 100)
	pool.RegisterCluster("staging", 50)
	pool.RegisterDevice("node1")
	pool.RegisterDevice("node2")

	ctx := context.Background()

	// Free device should be allocatable by any cluster
	can, err := pool.CanAllocate(ctx, "prod", "node1")
	if err != nil || !can {
		t.Fatalf("expected prod to allocate free node1, got can=%v err=%v", can, err)
	}

	pool.Allocate("prod", "node1")

	// Same cluster can re-allocate
	can, _ = pool.CanAllocate(ctx, "prod", "node1")
	if !can {
		t.Fatal("same cluster should be able to re-allocate its own device")
	}

	// Lower priority cluster cannot allocate device owned by higher priority
	can, _ = pool.CanAllocate(ctx, "staging", "node1")
	if can {
		t.Fatal("lower priority cluster should not be able to allocate higher priority's device")
	}

	// Higher priority cluster CAN allocate device owned by lower priority
	pool.Allocate("staging", "node2")
	can, _ = pool.CanAllocate(ctx, "prod", "node2")
	if !can {
		t.Fatal("higher priority cluster should be able to preempt lower priority's device")
	}

	// Release and verify free
	pool.Release("prod", "node1")
	if owner := pool.Owner("node1"); owner != "" {
		t.Fatalf("expected empty owner after release, got %q", owner)
	}

	// After release, any cluster can allocate
	can, _ = pool.CanAllocate(ctx, "staging", "node1")
	if !can {
		t.Fatal("any cluster should be able to allocate a released device")
	}
}

func TestNodePool_WorkloadScoring(t *testing.T) {
	pool := NewNodePool()
	pool.RegisterCluster("clusterA", 50)
	pool.RegisterCluster("clusterB", 50) // Same priority
	pool.RegisterDevice("node1")

	scorer := &mockScorer{scores: map[string]int64{
		"clusterA": 100,
		"clusterB": 200,
	}}
	pool.SetWorkloadScorer(scorer)

	// Allocate to clusterA
	pool.Allocate("clusterA", "node1")

	ctx := context.Background()

	// clusterB has higher workload score, should be able to preempt
	can, _ := pool.CanAllocate(ctx, "clusterB", "node1")
	if !can {
		t.Fatal("cluster with higher workload score should preempt when priorities are equal")
	}

	// clusterA should NOT be able to preempt itself (lower workload score than clusterB)
	pool.Allocate("clusterB", "node1")
	can, _ = pool.CanAllocate(ctx, "clusterA", "node1")
	if can {
		t.Fatal("cluster with lower workload score should not preempt when priorities are equal")
	}
}

func TestNodePool_FreeAndClusterDevices(t *testing.T) {
	pool := NewNodePool()
	pool.RegisterCluster("prod", 100)
	pool.RegisterDevice("node1")
	pool.RegisterDevice("node2")
	pool.RegisterDevice("node3")

	pool.Allocate("prod", "node1")
	pool.Allocate("prod", "node2")

	free := pool.FreeDevices()
	if len(free) != 1 || free[0] != "node3" {
		t.Fatalf("expected 1 free device (node3), got %v", free)
	}

	clusterDevices := pool.ClusterDevices("prod")
	if len(clusterDevices) != 2 {
		t.Fatalf("expected 2 cluster devices, got %v", clusterDevices)
	}
}

type mockScorer struct {
	scores map[string]int64
}

func (m *mockScorer) Score(_ context.Context, clusterName string) (int64, error) {
	return m.scores[clusterName], nil
}
