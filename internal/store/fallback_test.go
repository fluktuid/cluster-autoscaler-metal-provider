package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
	drainer "github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodeCleaner"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

type memoryJournal struct {
	state fallbackState
	fail  bool
}

func (j *memoryJournal) Load(context.Context) (fallbackState, error) {
	if j.state.Records == nil {
		j.state = fallbackState{Version: 1, Records: map[string]fallbackRecord{}}
	}
	return j.state, nil
}
func (j *memoryJournal) Save(_ context.Context, state fallbackState) error {
	if j.fail {
		return errors.New("journal unavailable")
	}
	j.state = state
	return nil
}

type fallbackPower struct {
	on                map[string]bool
	failOn            map[string]bool
	onCalls, offCalls []string
}

func (p *fallbackPower) PowerOn(_ context.Context, device string) error {
	p.onCalls = append(p.onCalls, device)
	if p.failOn[device] {
		return errors.New("power-on failed")
	}
	p.on[device] = true
	return nil
}
func (p *fallbackPower) PowerOff(_ context.Context, device string) error {
	p.on[device] = false
	p.offCalls = append(p.offCalls, device)
	return nil
}
func (p *fallbackPower) GetDevicePoEState(_ context.Context, device string) (bool, error) {
	return p.on[device], nil
}

type fallbackCleaner struct {
	drained, removed []string
	err              error
	client           *fake.Clientset
}

func (c *fallbackCleaner) DrainAndRemove(ctx context.Context, n string) (bool, error) {
	ok, err := c.Drain(ctx, n)
	if !ok || err != nil {
		return ok, err
	}
	return c.Remove(ctx, n)
}
func (c *fallbackCleaner) Drain(ctx context.Context, n string) (bool, error) {
	c.drained = append(c.drained, n)
	if c.err != nil {
		return false, c.err
	}
	node, err := c.client.CoreV1().Nodes().Get(ctx, n, metav1.GetOptions{})
	if err != nil {
		return false, err
	}
	node.Spec.Unschedulable = true
	_, err = c.client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	return err == nil, err
}
func (c *fallbackCleaner) Remove(_ context.Context, n string) (bool, error) {
	c.removed = append(c.removed, n)
	return true, nil
}

func setupFallback(t *testing.T, allow bool) (*FallbackController, *NodeGroupHandler, *fake.Clientset, *fallbackPower, *fallbackCleaner, *memoryJournal, *time.Time) {
	t.Helper()
	client := fake.NewSimpleClientset()
	power := &fallbackPower{on: map[string]bool{}}
	cleaner := &fallbackCleaner{client: client}
	s := NewNodeStoreWithNodeCleanerAndLister(power, cleaner, drainer.NewNodeLister(client))
	s.RegisterGroup("workers", []string{"w1", "w2", "w3"}, 0, 3)
	journal := &memoryJournal{}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f := &FallbackController{store: s, powerState: power, journal: journal, options: config.FallbackConfig{Interval: time.Second, BootTimeout: 5 * time.Minute, ReadyDuration: time.Minute, Cooldown: time.Hour, MaxAttempts: 3, AllowUnregisteredPowerOff: allow}, now: func() time.Time { return now }}
	if err := f.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	ng, _ := s.NodeGroup("workers")
	return f, ng.(*NodeGroupHandler), client, power, cleaner, journal, &now
}

func addReady(t *testing.T, client *fake.Clientset, name string) {
	t.Helper()
	_, err := client.CoreV1().Nodes().Create(context.Background(), &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)}, Spec: corev1.NodeSpec{ProviderID: name}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFallbackReplacesFailedBootAndQuarantines(t *testing.T) {
	ctx := context.Background()
	f, h, client, power, _, _, now := setupFallback(t, true)
	if err := h.Increase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Minute)
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	if !power.on["w1"] || !power.on["w2"] || h.Size() != 1 || len(h.Nodes()) != 1 || h.Nodes()[0] != "w2" {
		t.Fatalf("replacement not started correctly: power=%v nodes=%v", power.on, h.Nodes())
	}
	addReady(t, client, "w2")
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.Delete(ctx, []string{"w1"}); err == nil {
		t.Fatal("allowed scale-down of failed device during replacement")
	}
	if err := h.Delete(ctx, []string{"w2"}); err == nil {
		t.Fatal("allowed scale-down of replacement during fallback")
	}
	if !power.on["w1"] {
		t.Fatal("failed device stopped before stabilization")
	}
	*now = now.Add(time.Minute)
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	if power.on["w1"] || len(power.offCalls) != 1 {
		t.Fatalf("failed device not stopped: %v", power.offCalls)
	}
	if got := f.snapshot()[recordKey("workers", "w1")]; got.Phase != "quarantined" || !got.CooldownUntil.Equal(now.Add(time.Hour)) {
		t.Fatalf("bad quarantine: %+v", got)
	}
	if err := h.Increase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if !power.on["w3"] || power.on["w1"] {
		t.Fatalf("quarantined device reused: %v", power.on)
	}
}

func TestFallbackDoesNotPowerOffUnregisteredByDefault(t *testing.T) {
	ctx := context.Background()
	_, h, client, power, _, _, now := setupFallback(t, false)
	if err := h.Increase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Minute)
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	addReady(t, client, "w2")
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	if !power.on["w1"] || len(power.offCalls) != 0 {
		t.Fatalf("unsafe power off: %v", power.offCalls)
	}
	// Once an operator switches the port off, quarantine can begin without an automatic power-off.
	power.on["w1"] = false
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := h.fallback.snapshot()[recordKey("workers", "w1")]; got.Phase != "quarantined" {
		t.Fatalf("manual shutdown not recorded: %+v", got)
	}
}

func TestFallbackDrainsLateJoiningNode(t *testing.T) {
	ctx := context.Background()
	_, h, client, power, cleaner, _, now := setupFallback(t, false)
	if err := h.Increase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Minute)
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	addReady(t, client, "w1")
	addReady(t, client, "w2")
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	cleaner.err = errors.New("PDB blocked")
	if err := h.reconcileFallback(ctx); err == nil {
		t.Fatal("expected drain error")
	}
	if !power.on["w1"] {
		t.Fatal("powered off despite drain error")
	}
	cleaner.err = nil
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := client.CoreV1().Nodes().Get(ctx, "w1", metav1.GetOptions{})
	if power.on["w1"] || !apierrors.IsNotFound(err) {
		t.Fatalf("failed to drain/remove: %+v, get error %v", cleaner, err)
	}
}

func TestFallbackFailsClosedOnNodeOrJournalError(t *testing.T) {
	ctx := context.Background()
	_, h, client, power, _, journal, _ := setupFallback(t, true)
	journal.fail = true
	if err := h.Increase(ctx, 1); err == nil {
		t.Fatal("expected journal error")
	}
	if len(power.onCalls) != 0 || h.Size() != 0 {
		t.Fatal("powered on without durable state")
	}
	journal.fail = false
	client.PrependReactor("list", "nodes", func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, fmt.Errorf("API unavailable") })
	if err := h.Increase(ctx, 1); err == nil {
		t.Fatal("expected node list error")
	}
	if len(power.onCalls) != 0 {
		t.Fatal("powered on without node state")
	}
}

func TestFallbackAfterPowerRequestFailure(t *testing.T) {
	ctx := context.Background()
	_, h, _, power, _, _, now := setupFallback(t, true)
	power.failOn = map[string]bool{"w1": true}
	if err := h.Increase(ctx, 1); err == nil {
		t.Fatal("expected initial power-on error")
	}
	if h.Size() != 1 {
		t.Fatal("uncertain power request lost its target")
	}
	*now = now.Add(5 * time.Minute)
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	if !power.on["w2"] || h.Size() != 1 || h.Nodes()[0] != "w2" {
		t.Fatalf("did not replace failed power request: %+v, %v", power, h.Nodes())
	}
}

func TestFallbackAttemptLimitAndLateNodeAccounting(t *testing.T) {
	ctx := context.Background()
	f, h, _, power, _, _, now := setupFallback(t, true)
	if err := h.Increase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		*now = now.Add(5 * time.Minute)
		if err := h.reconcileFallback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(power.onCalls) != 3 || h.Size() != 1 || h.Nodes()[0] != "w3" {
		t.Fatalf("attempt limit: calls %v nodes %v", power.onCalls, h.Nodes())
	}
	if _, err := f.store.NodeGroupForNode("w1"); err != nil {
		t.Fatal(err)
	}
	if h.Size() != 1 {
		t.Fatalf("retired node inflated target: %d", h.Size())
	}
	h.SyncNodes([]string{"w1"})
	if h.Size() != 1 || h.Nodes()[0] != "w3" {
		t.Fatalf("sync restored retired node: %v", h.Nodes())
	}
}

func TestQuarantineRelinksEarlierFailures(t *testing.T) {
	ctx := context.Background()
	f, _, _, _, _, _, _ := setupFallback(t, true)
	if err := f.update(ctx, func(m map[string]fallbackRecord) error {
		m[recordKey("workers", "w3")] = fallbackRecord{Group: "workers", Device: "w3", Phase: "retiring", Replacement: "w1"}
		m[recordKey("workers", "w1")] = fallbackRecord{Group: "workers", Device: "w1", Phase: "retiring", Replacement: "w2"}
		m[recordKey("workers", "w2")] = fallbackRecord{Group: "workers", Device: "w2", Phase: "ready"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.quarantine(ctx, recordKey("workers", "w1")); err != nil {
		t.Fatal(err)
	}
	if got := f.snapshot()[recordKey("workers", "w3")].Replacement; got != "w2" {
		t.Fatalf("previous failure still points to quarantined device: %s", got)
	}
}

func TestFallbackRejectsDuplicateDeviceOwnership(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	power := &fallbackPower{on: map[string]bool{}}
	s := NewNodeStoreWithNodeCleanerAndLister(power, &fallbackCleaner{client: client}, drainer.NewNodeLister(client))
	s.RegisterGroup("one", []string{"w1"}, 0, 1)
	s.RegisterGroup("two", []string{"w1"}, 0, 1)
	f := &FallbackController{store: s, powerState: power, journal: &memoryJournal{}, options: config.FallbackConfig{}, now: time.Now}
	if err := f.Initialize(ctx); err == nil {
		t.Fatal("expected duplicate device ownership error")
	}
}

func TestFallbackPausesForMismatchedIdentity(t *testing.T) {
	ctx := context.Background()
	_, h, client, power, _, _, now := setupFallback(t, true)
	if err := h.Increase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	_, err := client.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "w3"}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Minute)
	if err := h.reconcileFallback(ctx); err == nil {
		t.Fatal("expected identity error")
	}
	if len(power.onCalls) != 1 || len(power.offCalls) != 0 {
		t.Fatalf("acted with invalid identity: %+v", power)
	}
}

func TestFallbackConfigMapJournalRejectsConcurrentWrite(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	j := &configMapJournal{client: client, namespace: "ns", name: "state"}
	state, err := j.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state.Records[recordKey("g", "d")] = fallbackRecord{Group: "g", Device: "d", Phase: "starting"}
	if err := j.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	cm, err := client.CoreV1().ConfigMaps("ns").Get(ctx, "state", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cm.ResourceVersion = "another-writer"
	if _, err = client.CoreV1().ConfigMaps("ns").Update(ctx, cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = j.Save(ctx, state); err == nil {
		t.Fatal("expected concurrent write rejection")
	}
	j2 := &configMapJournal{client: client, namespace: "ns", name: "state"}
	restored, err := j2.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Records[recordKey("g", "d")].Device != "d" {
		t.Fatal("durable state lost")
	}
}

func TestFallbackStateSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	f, h, client, power, cleaner, journal, now := setupFallback(t, true)
	if err := h.Increase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Minute)
	if err := h.reconcileFallback(ctx); err != nil {
		t.Fatal(err)
	}
	s2 := NewNodeStoreWithNodeCleanerAndLister(power, cleaner, drainer.NewNodeLister(client))
	s2.RegisterGroup("workers", []string{"w1", "w2", "w3"}, 0, 3)
	f2 := &FallbackController{store: s2, powerState: power, journal: journal, options: f.options, now: func() time.Time { return *now }}
	if err := f2.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	ng, _ := s2.NodeGroup("workers")
	if ng.Size() != 1 || ng.Nodes()[0] != "w2" {
		t.Fatalf("failed to restore target: %v", ng.Nodes())
	}
	if r := f2.snapshot()[recordKey("workers", "w1")]; r.Phase != "retiring" || r.Replacement != "w2" {
		t.Fatalf("lost retirement: %+v", r)
	}
}
