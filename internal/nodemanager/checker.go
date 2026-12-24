package nodemanager

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// DesiredState represents the desired power state for a device.
type DesiredState struct {
	DeviceName string
	PoEEnabled bool
}

// DeviceState tracks the desired state and boot timing for a device.
type DeviceState struct {
	PoEEnabled    bool
	PowerOnTime   time.Time // When PoE was enabled
	RetryCount    int       // Number of boot retries attempted
	LastRetryTime time.Time // Last time a retry was attempted
}

// PoEStateChecker periodically checks if all PoE devices are in their desired state
// and verifies that nodes boot correctly.
type PoEStateChecker struct {
	registry      *Registry
	nodeLister    NodeListerAPI
	interval      time.Duration
	bootTimeout   time.Duration // Time to wait for a node to boot before retrying
	maxRetries    int           // Maximum number of boot retries
	retryInterval time.Duration // Minimum time between retries
	desiredStates map[string]*DeviceState
	mu            sync.RWMutex
	stopCh        chan struct{}
	stopOnce      sync.Once
	wg            sync.WaitGroup
}

// NodeListerAPI defines the interface for listing cluster nodes.
type NodeListerAPI interface {
	ListNodes(ctx context.Context) ([]string, error)
	ListReadyNodes(ctx context.Context) ([]string, error)
}

// PoEStateCheckerOptions configures the PoE state checker.
type PoEStateCheckerOptions struct {
	Interval      time.Duration
	BootTimeout   time.Duration
	MaxRetries    int
	RetryInterval time.Duration
}

// DefaultPoEStateCheckerOptions returns default options.
func DefaultPoEStateCheckerOptions() PoEStateCheckerOptions {
	return PoEStateCheckerOptions{
		Interval:      60 * time.Second,
		BootTimeout:   5 * time.Minute,
		MaxRetries:    3,
		RetryInterval: 2 * time.Minute,
	}
}

// NewPoEStateChecker creates a new PoE state checker.
func NewPoEStateChecker(registry *Registry, interval time.Duration) *PoEStateChecker {
	opts := DefaultPoEStateCheckerOptions()
	if interval > 0 {
		opts.Interval = interval
	}
	return NewPoEStateCheckerWithOptions(registry, nil, opts)
}

// NewPoEStateCheckerWithOptions creates a new PoE state checker with full options.
func NewPoEStateCheckerWithOptions(registry *Registry, nodeLister NodeListerAPI, opts PoEStateCheckerOptions) *PoEStateChecker {
	if opts.Interval <= 0 {
		opts.Interval = 60 * time.Second
	}
	if opts.BootTimeout <= 0 {
		opts.BootTimeout = 5 * time.Minute
	}
	if opts.MaxRetries <= 0 {
		opts.MaxRetries = 3
	}
	if opts.RetryInterval <= 0 {
		opts.RetryInterval = 2 * time.Minute
	}

	return &PoEStateChecker{
		registry:      registry,
		nodeLister:    nodeLister,
		interval:      opts.Interval,
		bootTimeout:   opts.BootTimeout,
		maxRetries:    opts.MaxRetries,
		retryInterval: opts.RetryInterval,
		desiredStates: make(map[string]*DeviceState),
		stopCh:        make(chan struct{}),
	}
}

// SetNodeLister sets the node lister for checking if nodes are booted.
func (c *PoEStateChecker) SetNodeLister(lister NodeListerAPI) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nodeLister = lister
}

// SetDesiredState sets the desired PoE state for a device.
func (c *PoEStateChecker) SetDesiredState(deviceName string, enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	state, exists := c.desiredStates[deviceName]
	if !exists {
		state = &DeviceState{}
		c.desiredStates[deviceName] = state
	}

	// If turning on, record the time
	if enabled && !state.PoEEnabled {
		state.PowerOnTime = time.Now()
		state.RetryCount = 0
		state.LastRetryTime = time.Time{}
	}

	state.PoEEnabled = enabled
	log.Debug().Str("device", deviceName).Bool("enabled", enabled).Msg("set desired PoE state")
}

// RemoveDesiredState removes the desired state tracking for a device.
func (c *PoEStateChecker) RemoveDesiredState(deviceName string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.desiredStates, deviceName)
	log.Debug().Str("device", deviceName).Msg("removed desired PoE state tracking")
}

// GetDesiredState returns the desired PoE state for a device.
func (c *PoEStateChecker) GetDesiredState(deviceName string) (bool, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	state, ok := c.desiredStates[deviceName]
	if !ok {
		return false, false
	}
	return state.PoEEnabled, true
}

// Start begins the periodic checking of PoE states.
func (c *PoEStateChecker) Start(ctx context.Context) {
	c.wg.Add(1)
	go c.run(ctx)
	log.Info().
		Dur("interval", c.interval).
		Dur("bootTimeout", c.bootTimeout).
		Int("maxRetries", c.maxRetries).
		Msg("PoE state checker started")
}

// Stop stops the periodic checking.
func (c *PoEStateChecker) Stop() {
	c.stopOnce.Do(func() { close(c.stopCh) })
	c.wg.Wait()
	log.Info().Msg("PoE state checker stopped")
}

// CheckAll checks all tracked devices and returns a map of devices with mismatched states.
func (c *PoEStateChecker) CheckAll(ctx context.Context) map[string]StateMismatch {
	c.mu.RLock()
	states := make(map[string]*DeviceState)
	for k, v := range c.desiredStates {
		// Copy the state to avoid holding the lock
		stateCopy := *v
		states[k] = &stateCopy
	}
	c.mu.RUnlock()

	mismatches := make(map[string]StateMismatch)

	for deviceName, state := range states {
		if !state.PoEEnabled {
			// Device should be off, no need to check boot status
			continue
		}

		// Check if this device supports PoE state queries
		providerType, ok := c.registry.ProviderTypeFor(deviceName)
		if !ok {
			log.Warn().Str("device", deviceName).Msg("device not found in registry")
			continue
		}

		// Skip WOL devices as they don't support state queries
		if providerType != ProviderTypeHPSwitch && providerType != ProviderTypeUnifiSwitch {
			continue
		}

		actualState, err := c.registry.GetDevicePoEState(ctx, deviceName)
		if err != nil {
			log.Error().Err(err).Str("device", deviceName).Msg("failed to get PoE state")
			continue
		}

		if actualState != state.PoEEnabled {
			mismatch := StateMismatch{
				DeviceName:   deviceName,
				DesiredState: state.PoEEnabled,
				ActualState:  actualState,
			}
			mismatches[deviceName] = mismatch

			log.Warn().
				Str("device", deviceName).
				Bool("desired", state.PoEEnabled).
				Bool("actual", actualState).
				Msg("PoE state mismatch detected")
		}
	}

	return mismatches
}

// CheckNodeBoot checks if nodes that should be powered on have booted correctly.
// Returns a list of devices that need a boot retry.
func (c *PoEStateChecker) CheckNodeBoot(ctx context.Context) []BootRetryNeeded {
	if c.nodeLister == nil {
		return nil
	}

	// Get list of ready nodes in the cluster
	readyNodes, err := c.nodeLister.ListReadyNodes(ctx)
	if err != nil {
		log.Error().Err(err).Msg("failed to list ready nodes")
		return nil
	}

	readyNodeSet := make(map[string]bool)
	for _, node := range readyNodes {
		readyNodeSet[node] = true
	}

	c.mu.RLock()
	states := make(map[string]*DeviceState)
	for k, v := range c.desiredStates {
		stateCopy := *v
		states[k] = &stateCopy
	}
	c.mu.RUnlock()

	var retriesNeeded []BootRetryNeeded
	now := time.Now()

	for deviceName, state := range states {
		if !state.PoEEnabled {
			// Device should be off, no boot check needed
			continue
		}

		// Check if enough time has passed since power on
		timeSincePowerOn := now.Sub(state.PowerOnTime)
		if timeSincePowerOn < c.bootTimeout {
			log.Debug().
				Str("device", deviceName).
				Dur("timeSincePowerOn", timeSincePowerOn).
				Dur("bootTimeout", c.bootTimeout).
				Msg("device still within boot timeout, skipping check")
			continue
		}

		// Check if the node has booted (appears in ready nodes)
		// Try to match the device name with node names
		nodeBooted := false
		for nodeName := range readyNodeSet {
			if nodeName == deviceName || containsDeviceName(nodeName, deviceName) {
				nodeBooted = true
				break
			}
		}

		if nodeBooted {
			log.Debug().Str("device", deviceName).Msg("node booted successfully")
			continue
		}

		// Node has not booted - check retry conditions
		if state.RetryCount >= c.maxRetries {
			log.Error().
				Str("device", deviceName).
				Int("retryCount", state.RetryCount).
				Int("maxRetries", c.maxRetries).
				Msg("node failed to boot after max retries, giving up")
			continue
		}

		// Check if enough time has passed since last retry
		if !state.LastRetryTime.IsZero() {
			timeSinceLastRetry := now.Sub(state.LastRetryTime)
			if timeSinceLastRetry < c.retryInterval {
				log.Debug().
					Str("device", deviceName).
					Dur("timeSinceLastRetry", timeSinceLastRetry).
					Dur("retryInterval", c.retryInterval).
					Msg("too soon since last retry, skipping")
				continue
			}
		}

		retriesNeeded = append(retriesNeeded, BootRetryNeeded{
			DeviceName:  deviceName,
			RetryCount:  state.RetryCount + 1,
			PowerOnTime: state.PowerOnTime,
		})

		log.Warn().
			Str("device", deviceName).
			Int("retryCount", state.RetryCount+1).
			Dur("timeSincePowerOn", timeSincePowerOn).
			Msg("node not booted after timeout, retry needed")
	}

	return retriesNeeded
}

// containsDeviceName checks if a node name contains or matches a device name.
func containsDeviceName(nodeName, deviceName string) bool {
	// Common patterns: node name ends with device name, or contains it
	return len(nodeName) >= len(deviceName) &&
		(nodeName[len(nodeName)-len(deviceName):] == deviceName ||
			nodeName[:len(deviceName)] == deviceName)
}

// RetryBoot attempts to power cycle a device to retry booting.
func (c *PoEStateChecker) RetryBoot(ctx context.Context, deviceName string) error {
	c.mu.Lock()
	state, exists := c.desiredStates[deviceName]
	if !exists || !state.PoEEnabled {
		c.mu.Unlock()
		log.Debug().Str("device", deviceName).Msg("device not tracked or not powered on, skipping retry")
		return nil
	}
	state.RetryCount++
	state.LastRetryTime = time.Now()
	c.mu.Unlock()

	log.Warn().
		Str("device", deviceName).
		Int("retryCount", state.RetryCount).
		Msg("retrying boot: power cycling device")

	// Power cycle: turn off, wait, turn on
	if err := c.registry.PowerOff(ctx, deviceName); err != nil {
		log.Error().Err(err).Str("device", deviceName).Msg("failed to power off device for retry")
		return err
	}

	// Wait a bit before turning back on
	select {
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}

	if err := c.registry.PowerOn(ctx, deviceName); err != nil {
		log.Error().Err(err).Str("device", deviceName).Msg("failed to power on device for retry")
		return err
	}

	// Update power on time for next check cycle
	c.mu.Lock()
	if state, exists := c.desiredStates[deviceName]; exists {
		state.PowerOnTime = time.Now()
	}
	c.mu.Unlock()

	log.Info().
		Str("device", deviceName).
		Int("retryCount", state.RetryCount).
		Msg("boot retry initiated, device power cycled")

	return nil
}

// BootRetryNeeded represents a device that needs a boot retry.
type BootRetryNeeded struct {
	DeviceName  string
	RetryCount  int
	PowerOnTime time.Time
}

// run is the main loop that periodically checks PoE states.
func (c *PoEStateChecker) run(ctx context.Context) {
	defer c.wg.Done()

	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	// Do an initial check
	c.checkAndLog(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.checkAndLog(ctx)
		}
	}
}

// checkAndLog performs the check and logs results.
func (c *PoEStateChecker) checkAndLog(ctx context.Context) {
	// Check PoE state mismatches
	mismatches := c.CheckAll(ctx)

	if len(mismatches) == 0 {
		log.Debug().Msg("all PoE devices are in desired state")
	} else {
		log.Warn().Int("count", len(mismatches)).Msg("PoE state mismatches detected")
		for _, m := range mismatches {
			log.Warn().
				Str("device", m.DeviceName).
				Bool("desired", m.DesiredState).
				Bool("actual", m.ActualState).
				Msg("device not in desired state")
		}
	}

	// Check if nodes have booted correctly
	retriesNeeded := c.CheckNodeBoot(ctx)
	for _, retry := range retriesNeeded {
		log.Warn().
			Str("device", retry.DeviceName).
			Int("retryAttempt", retry.RetryCount).
			Time("powerOnTime", retry.PowerOnTime).
			Msg("node failed to boot, attempting retry")

		if err := c.RetryBoot(ctx, retry.DeviceName); err != nil {
			log.Error().
				Err(err).
				Str("device", retry.DeviceName).
				Msg("failed to retry boot")
		}
	}
}

// StateMismatch represents a mismatch between desired and actual PoE state.
type StateMismatch struct {
	DeviceName   string
	DesiredState bool
	ActualState  bool
}
