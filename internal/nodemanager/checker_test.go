package nodemanager

import (
	"context"
	"sync"
	"testing"
	"time"
)

// mockPoEController implements PoEController for testing.
type mockPoEController struct {
	mu       sync.Mutex
	states   map[int]bool
	getCalls []int
	setCalls []struct {
		port    int
		enabled bool
	}
}

func newMockPoEController() *mockPoEController {
	return &mockPoEController{
		states: make(map[int]bool),
	}
}

func (m *mockPoEController) SetPortPoE(ctx context.Context, port int, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setCalls = append(m.setCalls, struct {
		port    int
		enabled bool
	}{port, enabled})
	m.states[port] = enabled
	return nil
}

func (m *mockPoEController) GetPortPoE(ctx context.Context, port int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.getCalls = append(m.getCalls, port)
	return m.states[port], nil
}

func (m *mockPoEController) PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error {
	return nil
}

func (m *mockPoEController) setStateDirectly(port int, enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.states[port] = enabled
}

// mockNodeLister implements NodeListerAPI for testing.
type mockNodeLister struct {
	mu         sync.Mutex
	nodes      []string
	readyNodes []string
}

func newMockNodeLister() *mockNodeLister {
	return &mockNodeLister{}
}

func (m *mockNodeLister) ListNodes(ctx context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nodes, nil
}

func (m *mockNodeLister) ListReadyNodes(ctx context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.readyNodes, nil
}

func (m *mockNodeLister) setReadyNodes(nodes []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.readyNodes = nodes
}

func TestPoEStateChecker_SetDesiredState(t *testing.T) {
	registry := NewRegistry()
	checker := NewPoEStateChecker(registry, time.Second)

	checker.SetDesiredState("device1", true)
	checker.SetDesiredState("device2", false)

	state1, ok1 := checker.GetDesiredState("device1")
	if !ok1 || !state1 {
		t.Errorf("expected device1 state to be true, got %v", state1)
	}

	state2, ok2 := checker.GetDesiredState("device2")
	if !ok2 || state2 {
		t.Errorf("expected device2 state to be false, got %v", state2)
	}

	_, ok3 := checker.GetDesiredState("unknown")
	if ok3 {
		t.Error("expected unknown device to not have a state")
	}
}

func TestPoEStateChecker_RemoveDesiredState(t *testing.T) {
	registry := NewRegistry()
	checker := NewPoEStateChecker(registry, time.Second)

	checker.SetDesiredState("device1", true)
	checker.RemoveDesiredState("device1")

	_, ok := checker.GetDesiredState("device1")
	if ok {
		t.Error("expected device1 state to be removed")
	}
}

func TestPoEStateChecker_CheckAll_NoMismatches(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	// Set the actual state
	mock.setStateDirectly(1, true)

	checker := NewPoEStateChecker(registry, time.Second)
	checker.SetDesiredState("device1", true)

	ctx := context.Background()
	mismatches := checker.CheckAll(ctx)

	if len(mismatches) != 0 {
		t.Errorf("expected no mismatches, got %d", len(mismatches))
	}
}

func TestPoEStateChecker_CheckAll_WithMismatch(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	// Set the actual state to OFF
	mock.setStateDirectly(1, false)

	checker := NewPoEStateChecker(registry, time.Second)
	// Set desired state to ON
	checker.SetDesiredState("device1", true)

	ctx := context.Background()
	mismatches := checker.CheckAll(ctx)

	if len(mismatches) != 1 {
		t.Fatalf("expected 1 mismatch, got %d", len(mismatches))
	}

	mismatch, ok := mismatches["device1"]
	if !ok {
		t.Fatal("expected mismatch for device1")
	}

	if mismatch.DesiredState != true {
		t.Errorf("expected desired state to be true, got %v", mismatch.DesiredState)
	}
	if mismatch.ActualState != false {
		t.Errorf("expected actual state to be false, got %v", mismatch.ActualState)
	}
}

func TestPoEStateChecker_SkipsWOLDevices(t *testing.T) {
	registry := NewRegistry()

	// Register WOL provider
	registry.mu.Lock()
	registry.providers["test-wol"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeWOL},
	}
	registry.devices["wol-device"] = &deviceMapping{
		providerName: "test-wol",
		device:       DeviceInfo{Name: "wol-device"},
	}
	registry.mu.Unlock()

	checker := NewPoEStateChecker(registry, time.Second)
	checker.SetDesiredState("wol-device", true)

	ctx := context.Background()
	mismatches := checker.CheckAll(ctx)

	// WOL devices should be skipped, so no mismatches
	if len(mismatches) != 0 {
		t.Errorf("expected no mismatches for WOL device, got %d", len(mismatches))
	}
}

func TestTrackedRegistry_PowerOn(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	checker := NewPoEStateChecker(registry, time.Second)
	tracked := NewTrackedRegistry(registry, checker)

	ctx := context.Background()
	err := tracked.PowerOn(ctx, "device1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check that the desired state was tracked
	state, ok := checker.GetDesiredState("device1")
	if !ok || !state {
		t.Error("expected desired state to be tracked as true")
	}
}

func TestTrackedRegistry_PowerOff(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	checker := NewPoEStateChecker(registry, time.Second)
	tracked := NewTrackedRegistry(registry, checker)

	ctx := context.Background()
	err := tracked.PowerOff(ctx, "device1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check that the desired state was tracked
	state, ok := checker.GetDesiredState("device1")
	if !ok || state {
		t.Error("expected desired state to be tracked as false")
	}
}

func TestPoEStateChecker_CheckNodeBoot_NodeBooted(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()
	nodeLister := newMockNodeLister()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	opts := PoEStateCheckerOptions{
		Interval:      time.Second,
		BootTimeout:   100 * time.Millisecond, // Short timeout for testing
		MaxRetries:    3,
		RetryInterval: 50 * time.Millisecond,
	}
	checker := NewPoEStateCheckerWithOptions(registry, nodeLister, opts)

	// Power on the device
	checker.SetDesiredState("device1", true)

	// Wait for boot timeout to pass
	time.Sleep(150 * time.Millisecond)

	// Node is ready
	nodeLister.setReadyNodes([]string{"device1"})

	ctx := context.Background()
	retries := checker.CheckNodeBoot(ctx)

	if len(retries) != 0 {
		t.Errorf("expected no retries needed, got %d", len(retries))
	}
}

func TestPoEStateChecker_CheckNodeBoot_NodeNotBooted(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()
	nodeLister := newMockNodeLister()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	opts := PoEStateCheckerOptions{
		Interval:      time.Second,
		BootTimeout:   100 * time.Millisecond, // Short timeout for testing
		MaxRetries:    3,
		RetryInterval: 50 * time.Millisecond,
	}
	checker := NewPoEStateCheckerWithOptions(registry, nodeLister, opts)

	// Power on the device
	checker.SetDesiredState("device1", true)

	// Wait for boot timeout to pass
	time.Sleep(150 * time.Millisecond)

	// Node is NOT ready (empty list)
	nodeLister.setReadyNodes([]string{})

	ctx := context.Background()
	retries := checker.CheckNodeBoot(ctx)

	if len(retries) != 1 {
		t.Fatalf("expected 1 retry needed, got %d", len(retries))
	}

	if retries[0].DeviceName != "device1" {
		t.Errorf("expected device1, got %s", retries[0].DeviceName)
	}

	if retries[0].RetryCount != 1 {
		t.Errorf("expected retry count 1, got %d", retries[0].RetryCount)
	}
}

func TestPoEStateChecker_CheckNodeBoot_MaxRetriesExceeded(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()
	nodeLister := newMockNodeLister()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	opts := PoEStateCheckerOptions{
		Interval:      time.Second,
		BootTimeout:   50 * time.Millisecond,
		MaxRetries:    2,
		RetryInterval: 10 * time.Millisecond,
	}
	checker := NewPoEStateCheckerWithOptions(registry, nodeLister, opts)

	// Power on the device
	checker.SetDesiredState("device1", true)

	// Simulate retries
	checker.mu.Lock()
	checker.desiredStates["device1"].RetryCount = 2 // Already at max
	checker.mu.Unlock()

	// Wait for boot timeout to pass
	time.Sleep(100 * time.Millisecond)

	// Node is NOT ready
	nodeLister.setReadyNodes([]string{})

	ctx := context.Background()
	retries := checker.CheckNodeBoot(ctx)

	// Should not retry since max retries exceeded
	if len(retries) != 0 {
		t.Errorf("expected no retries (max exceeded), got %d", len(retries))
	}
}

func TestPoEStateChecker_RetryBoot(t *testing.T) {
	registry := NewRegistry()
	mock := newMockPoEController()

	// Register provider with mock controller
	registry.mu.Lock()
	registry.providers["test-switch"] = &providerEntry{
		config: ProviderConfig{Type: ProviderTypeHPSwitch},
		poe:    mock,
	}
	registry.devices["device1"] = &deviceMapping{
		providerName: "test-switch",
		device:       DeviceInfo{Name: "device1", Port: 1},
	}
	registry.mu.Unlock()

	checker := NewPoEStateChecker(registry, time.Second)
	checker.SetDesiredState("device1", true)

	ctx := context.Background()
	err := checker.RetryBoot(ctx, "device1")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify power cycle happened (off then on)
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if len(mock.setCalls) != 2 {
		t.Fatalf("expected 2 set calls (off, on), got %d", len(mock.setCalls))
	}

	if mock.setCalls[0].enabled != false {
		t.Error("first call should be power off")
	}

	if mock.setCalls[1].enabled != true {
		t.Error("second call should be power on")
	}
}
