package drainer

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.GracePeriodSeconds != 30 {
		t.Errorf("expected GracePeriodSeconds=30, got %d", cfg.GracePeriodSeconds)
	}
	if cfg.Timeout != 5*time.Minute {
		t.Errorf("expected Timeout=5m, got %v", cfg.Timeout)
	}
	if !cfg.IgnoreDaemonSets {
		t.Error("expected IgnoreDaemonSets=true")
	}
	if !cfg.DeleteEmptyDirData {
		t.Error("expected DeleteEmptyDirData=true")
	}
	if cfg.Force {
		t.Error("expected Force=false")
	}
}

func TestNoOpNodeCleaner(t *testing.T) {
	d := &NoOpNodeCleaner{}
	ctx := context.Background()

	ok, err := d.DrainAndRemove(ctx, "test-node")
	if err != nil {
		t.Errorf("DrainAndRemove should not return error, got %v", err)
	}
	if !ok {
		t.Error("DrainAndRemove should return true")
	}

	ok, err = d.Drain(ctx, "test-node")
	if err != nil {
		t.Errorf("Drain should not return error, got %v", err)
	}
	if !ok {
		t.Error("Drain should return true")
	}

	ok, err = d.Remove(ctx, "test-node")
	if err != nil {
		t.Errorf("Remove should not return error, got %v", err)
	}
	if !ok {
		t.Error("Remove should return true")
	}
}

func TestCordonNode(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-node",
		},
		Spec: corev1.NodeSpec{
			Unschedulable: false,
		},
	}

	client := fake.NewSimpleClientset(node)
	d := New(client, DefaultConfig())

	ctx := context.Background()
	ok, err := d.cordonNode(ctx, "test-node")
	if err != nil {
		t.Fatalf("cordonNode failed: %v", err)
	}
	if !ok {
		t.Error("cordonNode should return true")
	}

	// Verify node is cordoned
	updatedNode, err := client.CoreV1().Nodes().Get(ctx, "test-node", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get node: %v", err)
	}
	if !updatedNode.Spec.Unschedulable {
		t.Error("expected node to be unschedulable")
	}
}

func TestCordonNodeAlreadyCordoned(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-node",
		},
		Spec: corev1.NodeSpec{
			Unschedulable: true,
		},
	}

	client := fake.NewSimpleClientset(node)
	d := New(client, DefaultConfig())

	ctx := context.Background()
	ok, err := d.cordonNode(ctx, "test-node")
	if err != nil {
		t.Fatalf("cordonNode failed: %v", err)
	}
	if !ok {
		t.Error("cordonNode should return true for already cordoned node")
	}
}

func TestDeleteNode(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-node",
		},
	}

	client := fake.NewSimpleClientset(node)
	d := New(client, DefaultConfig())

	ctx := context.Background()
	ok, err := d.deleteNode(ctx, "test-node")
	if err != nil {
		t.Fatalf("deleteNode failed: %v", err)
	}
	if !ok {
		t.Error("deleteNode should return true")
	}

	// Verify node is deleted
	_, err = client.CoreV1().Nodes().Get(ctx, "test-node", metav1.GetOptions{})
	if err == nil {
		t.Error("expected node to be deleted")
	}
}

func TestFilterPodsForEviction(t *testing.T) {
	d := &NodeCleaner{
		config: DefaultConfig(),
	}

	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "normal-pod",
				Namespace: "default",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "mirror-pod",
				Namespace: "kube-system",
				Annotations: map[string]string{
					corev1.MirrorPodAnnotationKey: "mirror",
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "daemonset-pod",
				Namespace: "kube-system",
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "DaemonSet"},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "terminating-pod",
				Namespace:         "default",
				DeletionTimestamp: &metav1.Time{Time: time.Now()},
			},
		},
	}

	result := d.filterPodsForEviction(pods)

	if len(result) != 1 {
		t.Errorf("expected 1 pod to evict, got %d", len(result))
	}
	if result[0].Name != "normal-pod" {
		t.Errorf("expected normal-pod, got %s", result[0].Name)
	}
}

func TestIsDaemonSetPod(t *testing.T) {
	d := &NodeCleaner{}

	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name: "normal pod",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
			},
			expected: false,
		},
		{
			name: "daemonset pod",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
					OwnerReferences: []metav1.OwnerReference{
						{Kind: "DaemonSet"},
					},
				},
			},
			expected: true,
		},
		{
			name: "deployment pod",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test",
					OwnerReferences: []metav1.OwnerReference{
						{Kind: "ReplicaSet"},
					},
				},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := d.isDaemonSetPod(tt.pod)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestHasLocalStorage(t *testing.T) {
	d := &NodeCleaner{}

	tests := []struct {
		name     string
		pod      *corev1.Pod
		expected bool
	}{
		{
			name: "no volumes",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
			},
			expected: false,
		},
		{
			name: "with emptyDir",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{
						{
							Name: "cache",
							VolumeSource: corev1.VolumeSource{
								EmptyDir: &corev1.EmptyDirVolumeSource{},
							},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "with configmap",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: corev1.PodSpec{
					Volumes: []corev1.Volume{
						{
							Name: "config",
							VolumeSource: corev1.VolumeSource{
								ConfigMap: &corev1.ConfigMapVolumeSource{},
							},
						},
					},
				},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := d.hasLocalStorage(tt.pod)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestGetPodsOnNode(t *testing.T) {
	pods := []runtime.Object{
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod1",
				Namespace: "default",
			},
			Spec: corev1.PodSpec{
				NodeName: "test-node",
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod2",
				Namespace: "kube-system",
			},
			Spec: corev1.PodSpec{
				NodeName: "test-node",
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod3",
				Namespace: "default",
			},
			Spec: corev1.PodSpec{
				NodeName: "other-node",
			},
		},
	}

	client := fake.NewSimpleClientset(pods...)

	// Add reactor to handle field selector (fake client doesn't support it natively)
	client.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		listAction := action.(k8stesting.ListAction)
		fieldSelector := listAction.GetListRestrictions().Fields

		var filteredPods []corev1.Pod
		for _, obj := range pods {
			pod := obj.(*corev1.Pod)
			// Check if this is the right node using RequiresExactMatch
			if val, ok := fieldSelector.RequiresExactMatch("spec.nodeName"); ok {
				if pod.Spec.NodeName == val {
					filteredPods = append(filteredPods, *pod)
				}
			}
		}

		return true, &corev1.PodList{Items: filteredPods}, nil
	})

	d := New(client, DefaultConfig())

	ctx := context.Background()
	result, err := d.getPodsOnNode(ctx, "test-node")
	if err != nil {
		t.Fatalf("getPodsOnNode failed: %v", err)
	}

	if len(result) != 2 {
		t.Errorf("expected 2 pods, got %d", len(result))
	}
}
