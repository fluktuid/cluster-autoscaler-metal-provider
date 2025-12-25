package drainer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/retry"
)

// isForbiddenError checks if the error is a Kubernetes forbidden error.
func isForbiddenError(err error) bool {
	if apierrors.IsForbidden(err) {
		return true
	}
	// Also check for string match in case the error is wrapped
	return strings.Contains(err.Error(), "is forbidden")
}

// Config holds the drainer configuration.
type Config struct {
	// GracePeriodSeconds is the grace period for pod eviction.
	GracePeriodSeconds int64
	// Timeout is the maximum time to wait for draining.
	Timeout time.Duration
	// IgnoreDaemonSets ignores DaemonSet-managed pods during drain.
	IgnoreDaemonSets bool
	// DeleteEmptyDirData allows deletion of pods with emptyDir volumes.
	DeleteEmptyDirData bool
	// Force forces drain even if there are pods not managed by a controller.
	Force bool
	// SkipDrain skips the drain step but still cordons and deletes the node.
	// Useful when you want to remove a node quickly without waiting for pod eviction.
	SkipDrain bool
}

// DefaultConfig returns a default drainer configuration.
func DefaultConfig() Config {
	return Config{
		GracePeriodSeconds: 30,
		Timeout:            5 * time.Minute,
		IgnoreDaemonSets:   true,
		DeleteEmptyDirData: true,
		Force:              false,
	}
}

// Drainer handles draining and removing nodes from a Kubernetes cluster.
type Drainer struct {
	client kubernetes.Interface
	config Config
}

// New creates a new Drainer with the given Kubernetes client and config.
func New(client kubernetes.Interface, config Config) *Drainer {
	return &Drainer{
		client: client,
		config: config,
	}
}

// DrainAndRemove drains a node and removes it from the cluster.
// This should be called before powering off the node.
// If SkipDrain is set in config, it will only cordon and delete without draining.
// Returns (false, nil) if the operation is not possible due to permissions.
// Returns (false, error) if draining fails - the node will be uncordoned.
func (d *Drainer) DrainAndRemove(ctx context.Context, nodeName string) (bool, error) {
	log.Info().Str("node", nodeName).Bool("skipDrain", d.config.SkipDrain).Msg("DrainAndRemove: starting drain and remove process")

	// Step 1: Cordon the node (mark as unschedulable)
	log.Debug().Str("node", nodeName).Msg("DrainAndRemove: Step 1 - cordoning node")
	ok, err := d.cordonNode(ctx, nodeName)
	if err != nil {
		log.Error().Err(err).Str("node", nodeName).Msg("DrainAndRemove: failed to cordon node")
		return false, fmt.Errorf("failed to cordon node %s: %w", nodeName, err)
	}
	if !ok {
		log.Warn().Str("node", nodeName).Msg("DrainAndRemove: cordoning not possible, skipping drain and remove")
		return false, nil
	}
	log.Info().Str("node", nodeName).Msg("DrainAndRemove: node cordoned successfully")

	// Step 2: Drain the node (evict all pods) - skip if SkipDrain is set
	if !d.config.SkipDrain {
		log.Debug().Str("node", nodeName).Msg("DrainAndRemove: Step 2 - draining node")
		ok, err = d.drainNode(ctx, nodeName)
		if err != nil {
			// Uncordon node on failure to avoid leaving it in a bad state
			log.Warn().Err(err).Str("node", nodeName).Msg("DrainAndRemove: drain failed, uncordoning node")
			if uncordonErr := d.uncordonNode(ctx, nodeName); uncordonErr != nil {
				log.Error().Err(uncordonErr).Str("node", nodeName).Msg("DrainAndRemove: failed to uncordon node after drain failure")
			}
			return false, fmt.Errorf("failed to drain node %s: %w", nodeName, err)
		}
		if !ok {
			// Uncordon node if draining was not possible (e.g., permissions)
			log.Warn().Str("node", nodeName).Msg("DrainAndRemove: draining not possible, uncordoning node")
			if uncordonErr := d.uncordonNode(ctx, nodeName); uncordonErr != nil {
				log.Error().Err(uncordonErr).Str("node", nodeName).Msg("DrainAndRemove: failed to uncordon node")
			}
			return false, nil
		}
		log.Info().Str("node", nodeName).Msg("DrainAndRemove: node drained successfully")
	} else {
		log.Info().Str("node", nodeName).Msg("DrainAndRemove: skipping drain step as configured")
	}

	// Step 3: Remove the node from the cluster
	log.Debug().Str("node", nodeName).Msg("DrainAndRemove: Step 3 - deleting node from cluster")
	ok, err = d.deleteNode(ctx, nodeName)
	if err != nil {
		log.Error().Err(err).Str("node", nodeName).Msg("DrainAndRemove: failed to delete node")
		return false, fmt.Errorf("failed to delete node %s: %w", nodeName, err)
	}
	if !ok {
		log.Warn().Str("node", nodeName).Msg("DrainAndRemove: node deletion not possible (likely missing permissions)")
		return false, nil
	}

	log.Info().Str("node", nodeName).Msg("DrainAndRemove: node successfully drained and removed from cluster")
	return true, nil
}

// Drain only drains the node without removing it.
// Returns (false, nil) if the operation is not possible due to permissions.
// Returns (false, error) if draining fails - the node will be uncordoned.
func (d *Drainer) Drain(ctx context.Context, nodeName string) (bool, error) {
	log.Info().Str("node", nodeName).Msg("starting drain process")

	ok, err := d.cordonNode(ctx, nodeName)
	if err != nil {
		return false, fmt.Errorf("failed to cordon node %s: %w", nodeName, err)
	}
	if !ok {
		log.Warn().Str("node", nodeName).Msg("cordoning not possible, skipping drain")
		return false, nil
	}

	ok, err = d.drainNode(ctx, nodeName)
	if err != nil {
		// Uncordon node on failure to avoid leaving it in a bad state
		log.Warn().Err(err).Str("node", nodeName).Msg("drain failed, uncordoning node")
		if uncordonErr := d.uncordonNode(ctx, nodeName); uncordonErr != nil {
			log.Error().Err(uncordonErr).Str("node", nodeName).Msg("failed to uncordon node after drain failure")
		}
		return false, fmt.Errorf("failed to drain node %s: %w", nodeName, err)
	}
	if !ok {
		// Uncordon node if draining was not possible (e.g., permissions)
		log.Warn().Str("node", nodeName).Msg("draining not possible, uncordoning node")
		if uncordonErr := d.uncordonNode(ctx, nodeName); uncordonErr != nil {
			log.Error().Err(uncordonErr).Str("node", nodeName).Msg("failed to uncordon node")
		}
		return false, nil
	}

	log.Info().Str("node", nodeName).Msg("node successfully drained")
	return true, nil
}

// Remove removes a node from the cluster without draining.
// Returns (false, nil) if the operation is not possible due to permissions.
func (d *Drainer) Remove(ctx context.Context, nodeName string) (bool, error) {
	log.Info().Str("node", nodeName).Msg("removing node from cluster")
	return d.deleteNode(ctx, nodeName)
}

// cordonNode marks the node as unschedulable.
// Returns (false, nil) if cordoning is not possible due to permissions.
func (d *Drainer) cordonNode(ctx context.Context, nodeName string) (bool, error) {
	log.Debug().Str("node", nodeName).Msg("cordoning node")

	node, err := retry.Do(ctx, "get node for cordon", func(ctx context.Context) (*corev1.Node, error) {
		return d.client.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	})
	if err != nil {
		if isForbiddenError(err) {
			log.Warn().Err(err).Str("node", nodeName).Msg("no permission to get node, skipping cordon")
			return false, nil
		}
		if retry.IsContextCanceled(err) {
			return false, fmt.Errorf("context canceled while getting node: %w", err)
		}
		return false, fmt.Errorf("failed to get node: %w", err)
	}

	if node.Spec.Unschedulable {
		log.Debug().Str("node", nodeName).Msg("node already cordoned")
		return true, nil
	}

	node.Spec.Unschedulable = true
	_, err = retry.Do(ctx, "update node for cordon", func(ctx context.Context) (*corev1.Node, error) {
		return d.client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	})
	if err != nil {
		if isForbiddenError(err) {
			log.Warn().Err(err).Str("node", nodeName).Msg("no permission to update node, skipping cordon")
			return false, nil
		}
		if retry.IsContextCanceled(err) {
			return false, fmt.Errorf("context canceled while updating node: %w", err)
		}
		return false, fmt.Errorf("failed to update node: %w", err)
	}

	log.Info().Str("node", nodeName).Msg("node cordoned")
	return true, nil
}

// uncordonNode marks the node as schedulable again.
// This is called when draining fails to restore the node to its original state.
func (d *Drainer) uncordonNode(ctx context.Context, nodeName string) error {
	log.Debug().Str("node", nodeName).Msg("uncordoning node")

	node, err := retry.Do(ctx, "get node for uncordon", func(ctx context.Context) (*corev1.Node, error) {
		return d.client.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	})
	if err != nil {
		return fmt.Errorf("failed to get node: %w", err)
	}

	if !node.Spec.Unschedulable {
		log.Debug().Str("node", nodeName).Msg("node already schedulable")
		return nil
	}

	node.Spec.Unschedulable = false
	_, err = retry.Do(ctx, "update node for uncordon", func(ctx context.Context) (*corev1.Node, error) {
		return d.client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	})
	if err != nil {
		return fmt.Errorf("failed to update node: %w", err)
	}

	log.Info().Str("node", nodeName).Msg("node uncordoned")
	return nil
}

// drainNode evicts all pods from the node.
// Returns (false, nil) if draining is not possible due to permissions.
func (d *Drainer) drainNode(ctx context.Context, nodeName string) (bool, error) {
	log.Debug().Str("node", nodeName).Msg("draining node")

	// Create a context with timeout
	ctx, cancel := context.WithTimeout(ctx, d.config.Timeout)
	defer cancel()

	// Get all pods on the node
	pods, err := d.getPodsOnNode(ctx, nodeName)
	if err != nil {
		if isForbiddenError(err) {
			log.Warn().Err(err).Str("node", nodeName).Msg("no permission to list pods, skipping drain")
			return false, nil
		}
		return false, fmt.Errorf("failed to get pods on node: %w", err)
	}

	// Filter pods that need to be evicted
	podsToEvict := d.filterPodsForEviction(pods)
	log.Info().Str("node", nodeName).Int("totalPods", len(pods)).Int("toEvict", len(podsToEvict)).Msg("filtered pods for eviction")

	// Evict pods
	for _, pod := range podsToEvict {
		if err := d.evictPod(ctx, &pod); err != nil {
			if isForbiddenError(err) {
				log.Warn().Err(err).Str("pod", pod.Name).Str("namespace", pod.Namespace).Msg("no permission to evict pod, skipping drain")
				return false, nil
			}
			if d.config.Force {
				log.Warn().Err(err).Str("pod", pod.Name).Str("namespace", pod.Namespace).Msg("failed to evict pod, forcing deletion")
				if err := d.deletePod(ctx, &pod); err != nil {
					log.Error().Err(err).Str("pod", pod.Name).Str("namespace", pod.Namespace).Msg("failed to force delete pod")
				}
			} else {
				return false, fmt.Errorf("failed to evict pod %s/%s: %w", pod.Namespace, pod.Name, err)
			}
		}
	}

	// Wait for pods to be deleted
	if err := d.waitForPodsDeleted(ctx, nodeName, podsToEvict); err != nil {
		return false, fmt.Errorf("timeout waiting for pods to be deleted: %w", err)
	}

	log.Info().Str("node", nodeName).Msg("node drained successfully")
	return true, nil
}

// getPodsOnNode returns all pods scheduled on the given node.
func (d *Drainer) getPodsOnNode(ctx context.Context, nodeName string) ([]corev1.Pod, error) {
	fieldSelector := fields.SelectorFromSet(fields.Set{"spec.nodeName": nodeName})
	podList, err := retry.Do(ctx, "list pods on node", func(ctx context.Context) (*corev1.PodList, error) {
		return d.client.CoreV1().Pods("").List(ctx, metav1.ListOptions{
			FieldSelector: fieldSelector.String(),
		})
	})
	if err != nil {
		return nil, err
	}
	return podList.Items, nil
}

// filterPodsForEviction filters pods that should be evicted.
func (d *Drainer) filterPodsForEviction(pods []corev1.Pod) []corev1.Pod {
	var result []corev1.Pod

	for _, pod := range pods {
		// Skip mirror pods (static pods)
		if _, ok := pod.Annotations[corev1.MirrorPodAnnotationKey]; ok {
			log.Debug().Str("pod", pod.Name).Msg("skipping mirror pod")
			continue
		}

		// Skip DaemonSet pods if configured
		if d.config.IgnoreDaemonSets && d.isDaemonSetPod(&pod) {
			log.Debug().Str("pod", pod.Name).Msg("skipping DaemonSet pod")
			continue
		}

		// Skip pods that are already terminating
		if pod.DeletionTimestamp != nil {
			log.Debug().Str("pod", pod.Name).Msg("skipping terminating pod")
			continue
		}

		// Check for local storage (emptyDir)
		if !d.config.DeleteEmptyDirData && d.hasLocalStorage(&pod) {
			log.Warn().Str("pod", pod.Name).Msg("pod has local storage, skipping (use DeleteEmptyDirData to force)")
			continue
		}

		result = append(result, pod)
	}

	return result
}

// isDaemonSetPod checks if the pod is managed by a DaemonSet.
func (d *Drainer) isDaemonSetPod(pod *corev1.Pod) bool {
	for _, owner := range pod.OwnerReferences {
		if owner.Kind == "DaemonSet" {
			return true
		}
	}
	return false
}

// hasLocalStorage checks if the pod has emptyDir volumes.
func (d *Drainer) hasLocalStorage(pod *corev1.Pod) bool {
	for _, vol := range pod.Spec.Volumes {
		if vol.EmptyDir != nil {
			return true
		}
	}
	return false
}

// evictPod evicts a single pod using the eviction API.
func (d *Drainer) evictPod(ctx context.Context, pod *corev1.Pod) error {
	log.Debug().Str("pod", pod.Name).Str("namespace", pod.Namespace).Msg("evicting pod")

	eviction := &policyv1.Eviction{
		ObjectMeta: metav1.ObjectMeta{
			Name:      pod.Name,
			Namespace: pod.Namespace,
		},
		DeleteOptions: &metav1.DeleteOptions{
			GracePeriodSeconds: &d.config.GracePeriodSeconds,
		},
	}

	err := retry.DoNoResult(ctx, "evict pod", func(ctx context.Context) error {
		return d.client.PolicyV1().Evictions(pod.Namespace).Evict(ctx, eviction)
	})
	if err != nil {
		return err
	}

	log.Debug().Str("pod", pod.Name).Str("namespace", pod.Namespace).Msg("pod eviction initiated")
	return nil
}

// deletePod forcefully deletes a pod.
func (d *Drainer) deletePod(ctx context.Context, pod *corev1.Pod) error {
	gracePeriod := int64(0)
	return retry.DoNoResult(ctx, "delete pod", func(ctx context.Context) error {
		return d.client.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{
			GracePeriodSeconds: &gracePeriod,
		})
	})
}

// waitForPodsDeleted waits for all pods to be deleted from the node.
func (d *Drainer) waitForPodsDeleted(ctx context.Context, nodeName string, podsToWait []corev1.Pod) error {
	if len(podsToWait) == 0 {
		return nil
	}

	podNames := make(map[string]struct{})
	for _, pod := range podsToWait {
		key := fmt.Sprintf("%s/%s", pod.Namespace, pod.Name)
		podNames[key] = struct{}{}
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			currentPods, err := d.getPodsOnNode(ctx, nodeName)
			if err != nil {
				log.Warn().Err(err).Msg("failed to get pods, retrying")
				continue
			}

			remaining := 0
			for _, pod := range currentPods {
				key := fmt.Sprintf("%s/%s", pod.Namespace, pod.Name)
				if _, ok := podNames[key]; ok {
					// Only count pods that haven't started terminating
					if pod.DeletionTimestamp == nil {
						remaining++
					}
				}
			}

			if remaining == 0 {
				return nil
			}

			log.Debug().Int("remaining", remaining).Str("node", nodeName).Msg("waiting for pods to be deleted")
		}
	}
}

// deleteNode removes the node from the cluster.
// Returns (false, nil) if deletion is not possible due to permissions.
func (d *Drainer) deleteNode(ctx context.Context, nodeName string) (bool, error) {
	log.Info().Str("node", nodeName).Msg("deleting node from cluster")

	err := retry.DoNoResult(ctx, "delete node", func(ctx context.Context) error {
		return d.client.CoreV1().Nodes().Delete(ctx, nodeName, metav1.DeleteOptions{})
	})
	if err != nil {
		if isForbiddenError(err) {
			log.Warn().Err(err).Str("node", nodeName).Msg("no permission to delete node")
			return false, nil
		}
		if retry.IsContextCanceled(err) {
			return false, fmt.Errorf("context canceled while deleting node: %w", err)
		}
		log.Error().Err(err).Str("node", nodeName).Msg("failed to delete node from cluster")
		return false, fmt.Errorf("failed to delete node: %w", err)
	}

	log.Info().Str("node", nodeName).Msg("node successfully deleted from cluster")
	return true, nil
}
