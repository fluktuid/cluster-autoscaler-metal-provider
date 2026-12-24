package multicluster

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// K8sWorkloadScorer scores clusters by the sum of PriorityClass values
// of their pending (unschedulable) pods. Higher scores indicate more urgent
// need for additional nodes.
type K8sWorkloadScorer struct {
	mu       sync.RWMutex
	clients  map[string]kubernetes.Interface // clusterName -> k8s client
	cache    map[string]cachedScore
	cacheTTL time.Duration
}

type cachedScore struct {
	score     int64
	expiresAt time.Time
}

// NewK8sWorkloadScorer creates a new workload scorer.
func NewK8sWorkloadScorer(cacheTTL time.Duration) *K8sWorkloadScorer {
	if cacheTTL == 0 {
		cacheTTL = 30 * time.Second
	}
	return &K8sWorkloadScorer{
		clients:  make(map[string]kubernetes.Interface),
		cache:    make(map[string]cachedScore),
		cacheTTL: cacheTTL,
	}
}

// RegisterCluster registers a Kubernetes client for a cluster.
func (s *K8sWorkloadScorer) RegisterCluster(name string, client kubernetes.Interface) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clients[name] = client
}

// Score returns the sum of priority values of pending pods in the cluster.
// Results are cached for cacheTTL to avoid excessive API calls.
func (s *K8sWorkloadScorer) Score(ctx context.Context, clusterName string) (int64, error) {
	s.mu.RLock()
	if cached, ok := s.cache[clusterName]; ok && time.Now().Before(cached.expiresAt) {
		s.mu.RUnlock()
		return cached.score, nil
	}
	client, ok := s.clients[clusterName]
	s.mu.RUnlock()

	if !ok {
		return 0, nil
	}

	// List pending pods (pods that are not scheduled)
	pods, err := client.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: "status.phase=Pending",
	})
	if err != nil {
		log.Warn().Err(err).Str("cluster", clusterName).Msg("failed to list pending pods for workload scoring")
		return 0, err
	}

	var score int64
	for i := range pods.Items {
		pod := &pods.Items[i]
		// Check if the pod is unschedulable (has Unschedulable condition)
		for _, cond := range pod.Status.Conditions {
			if cond.Type == "PodScheduled" && cond.Status == "False" && cond.Reason == "Unschedulable" {
				// Use pod priority if set, otherwise count as 0
				if pod.Spec.Priority != nil {
					score += int64(*pod.Spec.Priority)
				} else {
					// Even without priority, count each pending pod as 1
					score++
				}
				break
			}
		}
	}

	// Cache the result
	s.mu.Lock()
	s.cache[clusterName] = cachedScore{
		score:     score,
		expiresAt: time.Now().Add(s.cacheTTL),
	}
	s.mu.Unlock()

	log.Debug().Str("cluster", clusterName).Int64("score", score).Msg("workload priority score computed")
	return score, nil
}
