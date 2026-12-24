package bootstrap

import (
	"context"
	"sync"
)

// Router dispatches lifecycle calls to the cluster-specific lifecycle manager.
// This ensures reset/bootstrapping is sent to the correct cluster endpoint.
type Router struct {
	mu           sync.RWMutex
	handlers     map[string]NodeLifecycleManager
	defaultRoute NodeLifecycleManager
}

// NewRouter creates a lifecycle router with an optional default handler.
func NewRouter(defaultRoute NodeLifecycleManager) *Router {
	if defaultRoute == nil {
		defaultRoute = &NoOp{}
	}
	return &Router{
		handlers:     make(map[string]NodeLifecycleManager),
		defaultRoute: defaultRoute,
	}
}

// Register registers a lifecycle handler for a cluster.
func (r *Router) Register(clusterName string, handler NodeLifecycleManager) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if handler == nil {
		handler = r.defaultRoute
	}
	r.handlers[clusterName] = handler
}

func (r *Router) handlerFor(clusterName string) NodeLifecycleManager {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if handler, ok := r.handlers[clusterName]; ok {
		return handler
	}
	return r.defaultRoute
}

// Bootstrap routes the bootstrap call to the requested cluster handler.
func (r *Router) Bootstrap(ctx context.Context, clusterName, deviceName string) error {
	return r.handlerFor(clusterName).Bootstrap(ctx, clusterName, deviceName)
}

// Reset routes the reset call to the requested cluster handler.
func (r *Router) Reset(ctx context.Context, clusterName, deviceName string) error {
	return r.handlerFor(clusterName).Reset(ctx, clusterName, deviceName)
}