package app

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestFallbackLeaderInterceptorCancelsOnLeadershipLoss(t *testing.T) {
	a := &App{}
	handler := func(ctx context.Context, _ interface{}) (interface{}, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if _, err := a.fallbackLeaderInterceptor(context.Background(), nil, &grpc.UnaryServerInfo{}, handler); status.Code(err) != codes.Unavailable {
		t.Fatalf("expected unavailable before leadership, got %v", err)
	}
	leader, cancel := context.WithCancel(context.Background())
	a.fallbackLeader = leader
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := a.fallbackLeaderInterceptor(context.Background(), nil, &grpc.UnaryServerInfo{}, func(ctx context.Context, req interface{}) (interface{}, error) {
			close(started)
			return handler(ctx, req)
		})
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("got %v, want canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("in-flight call not canceled")
	}
}
