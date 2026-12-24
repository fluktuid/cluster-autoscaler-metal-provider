package store

import (
	"context"
	"testing"
	"time"
)

type blockingPower struct{ started, release chan struct{} }

func (p *blockingPower) PowerOn(ctx context.Context, _ string) error {
	close(p.started)
	select {
	case <-p.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *blockingPower) PowerOff(context.Context, string) error { return nil }

func TestReadsContinueWhilePowerOperationBlocks(t *testing.T) {
	p := &blockingPower{started: make(chan struct{}), release: make(chan struct{})}
	s := NewNodeStore(p)
	s.RegisterGroup("workers", []string{"worker-1"}, 0, 1)
	ng, _ := s.NodeGroup("workers")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ng.Increase(ctx, 1) }()
	<-p.started
	readDone := make(chan struct{})
	go func() {
		_ = ng.Size()
		_ = ng.Nodes()
		_, _ = s.NodeGroupForNode("worker-1")
		close(readDone)
	}()
	select {
	case <-readDone:
	case <-time.After(time.Second):
		t.Fatal("node group reads blocked by power operation")
	}
	close(p.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type blockingCleaner struct{ started, release chan struct{} }

func (c *blockingCleaner) DrainAndRemove(ctx context.Context, _ string) (bool, error) {
	close(c.started)
	select {
	case <-c.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
func (c *blockingCleaner) Drain(context.Context, string) (bool, error)  { return true, nil }
func (c *blockingCleaner) Remove(context.Context, string) (bool, error) { return true, nil }

func TestReadsContinueWhileDrainBlocks(t *testing.T) {
	cleaner := &blockingCleaner{started: make(chan struct{}), release: make(chan struct{})}
	s := NewNodeStoreWithNodeCleaner(&mockPowerAPI{}, cleaner)
	s.RegisterGroup("workers", []string{"worker-1"}, 0, 1)
	ng, _ := s.NodeGroup("workers")
	ng.SyncNodes([]string{"worker-1"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ng.Delete(ctx, []string{"worker-1"}) }()
	<-cleaner.started
	readDone := make(chan struct{})
	go func() {
		_, _ = s.NodeGroup("workers")
		_ = ng.Size()
		_ = ng.Nodes()
		close(readDone)
	}()
	select {
	case <-readDone:
	case <-time.After(time.Second):
		t.Fatal("node group reads blocked by drain")
	}
	close(cleaner.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSyncPreservesPendingPowerOn(t *testing.T) {
	power := &mockPowerAPI{}
	s := NewNodeStore(power)
	s.RegisterGroup("workers", []string{"worker-1", "worker-2"}, 0, 2)
	ng, err := s.NodeGroup("workers")
	if err != nil {
		t.Fatal(err)
	}
	if err := ng.Increase(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	ng.SyncNodes(nil)
	if ng.Size() != 1 {
		t.Fatalf("pending target lost on sync: %d", ng.Size())
	}
	s.UpdateGroup("workers", []string{"worker-1", "worker-2"}, 0, 2)
	ng, _ = s.NodeGroup("workers")
	ng.SyncNodes(nil)
	if ng.Size() != 1 {
		t.Fatalf("pending target lost on config reload: %d", ng.Size())
	}
	ng.SyncNodes([]string{"worker-1"})
	ng.SyncNodes(nil)
	if ng.Size() != 0 {
		t.Fatalf("registered node not removed after it disappeared: %d", ng.Size())
	}
}
