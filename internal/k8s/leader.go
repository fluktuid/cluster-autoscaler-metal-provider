package k8s

import (
	"context"
	"os"
	"time"

	"github.com/rs/zerolog/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
)

const (
	// LeaderAddressAnnotation is the annotation key for storing leader address in the lease.
	LeaderAddressAnnotation = "cluster-autoscaler-metal-provider.tuxig.github.com/leader-address"
)

// LeaderElectionConfig holds configuration for leader election.
type LeaderElectionConfig struct {
	// LeaseName is the name of the lease resource.
	LeaseName string
	// LeaseNamespace is the namespace where the lease is created.
	LeaseNamespace string
	// Identity is the unique identifier for this instance.
	Identity string
	// Address is the network address where this instance can be reached (e.g., "10.0.0.1:50051").
	Address string
	// LeaseDuration is how long non-leaders wait before trying to acquire the lease.
	LeaseDuration time.Duration
	// RenewDeadline is how long the leader will try to renew the lease.
	RenewDeadline time.Duration
	// RetryPeriod is how often to try to acquire/renew the lease.
	RetryPeriod time.Duration
}

// DefaultLeaderElectionConfig returns default leader election configuration.
func DefaultLeaderElectionConfig() LeaderElectionConfig {
	return LeaderElectionConfig{
		LeaseName:      "cluster-autoscaler-metal-provider",
		LeaseNamespace: getNamespace(),
		Identity:       getIdentity(),
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}
}

// getIdentity returns a unique identifier for this instance.
// Uses POD_NAME if set, otherwise falls back to hostname.
func getIdentity() string {
	if podName := os.Getenv("POD_NAME"); podName != "" {
		return podName
	}
	hostname, _ := os.Hostname()
	return hostname
}

// getNamespace returns the namespace the pod is running in.
func getNamespace() string {
	// Try POD_NAMESPACE environment variable first (set via downward API)
	if ns := os.Getenv("POD_NAMESPACE"); ns != "" {
		return ns
	}
	// Try to read from the serviceaccount namespace file
	if ns, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace"); err == nil {
		return string(ns)
	}
	// Default to kube-system
	return "kube-system"
}

// LeaderElector manages leader election for high availability.
type LeaderElector struct {
	client   kubernetes.Interface
	config   LeaderElectionConfig
	elector  *leaderelection.LeaderElector
	lock     resourcelock.Interface
	isLeader bool
	stopCh   chan struct{}

	// leaderAddress stores the current leader's address (from lease annotation)
	leaderAddress string

	// leaderHealthCheckInterval is how often to check if the leader is still healthy
	leaderHealthCheckInterval time.Duration

	// Callbacks
	onStartedLeading func(ctx context.Context)
	onStoppedLeading func()
	onNewLeader      func(identity string)
	onLeaderLost     func() // Called when leader appears to be gone
}

// NewLeaderElector creates a new leader elector.
func NewLeaderElector(client kubernetes.Interface, config LeaderElectionConfig) *LeaderElector {
	// Set default identity if not provided
	if config.Identity == "" {
		config.Identity = getIdentity()
	}
	// Set default namespace if not provided
	if config.LeaseNamespace == "" {
		config.LeaseNamespace = getNamespace()
	}

	log.Debug().
		Str("identity", config.Identity).
		Str("address", config.Address).
		Str("leaseName", config.LeaseName).
		Str("leaseNamespace", config.LeaseNamespace).
		Dur("leaseDuration", config.LeaseDuration).
		Dur("renewDeadline", config.RenewDeadline).
		Dur("retryPeriod", config.RetryPeriod).
		Msg("creating leader elector")

	return &LeaderElector{
		client:                    client,
		config:                    config,
		stopCh:                    make(chan struct{}),
		leaderHealthCheckInterval: config.RetryPeriod * 2, // Check twice per retry period
	}
}

// OnStartedLeading sets the callback for when this instance becomes leader.
func (le *LeaderElector) OnStartedLeading(fn func(ctx context.Context)) {
	le.onStartedLeading = fn
}

// OnStoppedLeading sets the callback for when this instance loses leadership.
func (le *LeaderElector) OnStoppedLeading(fn func()) {
	le.onStoppedLeading = fn
}

// OnNewLeader sets the callback for when a new leader is elected.
func (le *LeaderElector) OnNewLeader(fn func(identity string)) {
	le.onNewLeader = fn
}

// OnLeaderLost sets the callback for when the leader appears to be gone.
// This is called when the health check detects that the leader is no longer responding.
func (le *LeaderElector) OnLeaderLost(fn func()) {
	le.onLeaderLost = fn
}

// IsLeader returns true if this instance is currently the leader.
func (le *LeaderElector) IsLeader() bool {
	return le.isLeader
}

// Start begins the leader election process.
// This method blocks until the context is cancelled or Stop is called.
func (le *LeaderElector) Start(ctx context.Context) error {
	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{
			Name:      le.config.LeaseName,
			Namespace: le.config.LeaseNamespace,
		},
		Client: le.client.CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{
			Identity: le.config.Identity,
		},
	}
	le.lock = lock

	log.Debug().
		Str("lockName", le.config.LeaseName).
		Str("lockNamespace", le.config.LeaseNamespace).
		Str("lockIdentity", le.config.Identity).
		Msg("created lease lock for leader election")

	lec := leaderelection.LeaderElectionConfig{
		Lock:            lock,
		ReleaseOnCancel: true,
		LeaseDuration:   le.config.LeaseDuration,
		RenewDeadline:   le.config.RenewDeadline,
		RetryPeriod:     le.config.RetryPeriod,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				le.isLeader = true
				le.leaderAddress = le.config.Address
				log.Info().
					Str("identity", le.config.Identity).
					Str("address", le.config.Address).
					Msg("started leading")
				log.Debug().
					Str("identity", le.config.Identity).
					Str("lease", le.config.LeaseName).
					Str("namespace", le.config.LeaseNamespace).
					Bool("isLeader", le.isLeader).
					Msg("leadership acquired, updating lease annotation")

				// Update lease with our address annotation
				le.updateLeaseAddress(ctx, le.config.Address)

				if le.onStartedLeading != nil {
					log.Debug().Msg("invoking onStartedLeading callback")
					le.onStartedLeading(ctx)
				}
			},
			OnStoppedLeading: func() {
				prevLeader := le.isLeader
				le.isLeader = false
				log.Info().
					Str("identity", le.config.Identity).
					Msg("stopped leading")
				log.Debug().
					Str("identity", le.config.Identity).
					Bool("wasLeader", prevLeader).
					Bool("isLeader", le.isLeader).
					Msg("leadership lost")
				if le.onStoppedLeading != nil {
					log.Debug().Msg("invoking onStoppedLeading callback")
					le.onStoppedLeading()
				}
			},
			OnNewLeader: func(identity string) {
				log.Debug().
					Str("newLeader", identity).
					Str("myIdentity", le.config.Identity).
					Bool("isMe", identity == le.config.Identity).
					Msg("new leader notification received")
				if identity == le.config.Identity {
					log.Info().Msg("this instance is now the leader")
					le.leaderAddress = le.config.Address
					log.Debug().
						Str("leaderAddress", le.leaderAddress).
						Msg("set leader address to self")
				} else {
					log.Info().
						Str("leader", identity).
						Msg("new leader elected, standing by")
					// Fetch leader address from lease annotation
					log.Debug().Msg("fetching leader address from lease annotation")
					le.fetchLeaderAddress(ctx)
					log.Debug().
						Str("leaderAddress", le.leaderAddress).
						Msg("fetched leader address")
				}
				if le.onNewLeader != nil {
					log.Debug().
						Str("newLeader", identity).
						Msg("invoking onNewLeader callback")
					le.onNewLeader(identity)
				}
			},
		},
	}

	log.Debug().Msg("creating Kubernetes leader elector")
	elector, err := leaderelection.NewLeaderElector(lec)
	if err != nil {
		log.Error().Err(err).Msg("failed to create leader elector")
		return err
	}
	le.elector = elector
	log.Debug().Msg("leader elector created successfully")

	log.Info().
		Str("identity", le.config.Identity).
		Str("address", le.config.Address).
		Str("lease", le.config.LeaseName).
		Str("namespace", le.config.LeaseNamespace).
		Dur("leaseDuration", le.config.LeaseDuration).
		Dur("renewDeadline", le.config.RenewDeadline).
		Dur("retryPeriod", le.config.RetryPeriod).
		Msg("starting leader election")

	// Run leader election in background
	log.Debug().Msg("starting leader election goroutine")
	go elector.Run(ctx)

	// Start leader health check goroutine (only for non-leaders)
	log.Debug().Msg("starting leader health check goroutine")
	go le.runLeaderHealthCheck(ctx)

	// Wait for stop signal or context cancellation
	log.Debug().Msg("leader election started, waiting for stop signal or context cancellation")
	select {
	case <-ctx.Done():
		log.Debug().
			Err(ctx.Err()).
			Bool("isLeader", le.isLeader).
			Msg("context cancelled, releasing lease")
		// Context cancelled, release lease if we're the leader
		le.releaseLease()
	case <-le.stopCh:
		log.Debug().
			Bool("isLeader", le.isLeader).
			Msg("stop signal received, releasing lease")
		le.releaseLease()
	}

	log.Debug().Msg("leader election stopped")
	return nil
}

// releaseLease explicitly releases the lease when shutting down.
func (le *LeaderElector) releaseLease() {
	log.Debug().
		Bool("isLeader", le.isLeader).
		Bool("hasLock", le.lock != nil).
		Msg("releaseLease called")

	if !le.isLeader || le.lock == nil {
		log.Debug().Msg("skipping lease release: not leader or no lock")
		return
	}

	log.Info().Msg("releasing leader lease...")

	// Create a short-lived context for the release operation
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	log.Debug().
		Str("lease", le.config.LeaseName).
		Str("namespace", le.config.LeaseNamespace).
		Msg("getting current lease record")

	// Get current lease record
	record, rawRecord, err := le.lock.Get(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("failed to get lease for release")
		return
	}

	log.Debug().
		Str("currentHolder", record.HolderIdentity).
		Str("myIdentity", le.config.Identity).
		Int("leaseDurationSeconds", record.LeaseDurationSeconds).
		Interface("rawRecord", rawRecord).
		Msg("retrieved lease record")

	// Only release if we're still the holder
	if record.HolderIdentity != le.config.Identity {
		log.Debug().
			Str("currentHolder", record.HolderIdentity).
			Str("myIdentity", le.config.Identity).
			Msg("not the lease holder, skipping release")
		return
	}

	// Update with empty holder to release
	log.Debug().Msg("clearing lease holder to release leadership")
	record.HolderIdentity = ""
	record.LeaseDurationSeconds = 1
	record.AcquireTime = metav1.Now()
	record.RenewTime = metav1.Now()

	if err := le.lock.Update(ctx, *record); err != nil {
		log.Warn().Err(err).Msg("failed to release lease")
	} else {
		log.Info().Msg("leader lease released successfully")
		log.Debug().
			Str("previousHolder", le.config.Identity).
			Msg("lease released, leadership transferred")
	}
}

// Stop stops the leader election process.
func (le *LeaderElector) Stop() {
	close(le.stopCh)
}

// GetLeader returns the current leader identity.
func (le *LeaderElector) GetLeader() string {
	if le.elector != nil {
		return le.elector.GetLeader()
	}
	return ""
}

// GetLeaderAddress returns the address of the current leader for proxying.
// The address is stored in the lease annotation and updated when leadership changes.
func (le *LeaderElector) GetLeaderAddress() string {
	return le.leaderAddress
}

// updateLeaseAddress updates the lease annotation with this instance's address.
func (le *LeaderElector) updateLeaseAddress(ctx context.Context, address string) {
	log.Debug().
		Str("lease", le.config.LeaseName).
		Str("namespace", le.config.LeaseNamespace).
		Str("address", address).
		Msg("updating lease with leader address annotation")

	lease, err := le.client.CoordinationV1().Leases(le.config.LeaseNamespace).Get(ctx, le.config.LeaseName, metav1.GetOptions{})
	if err != nil {
		log.Warn().Err(err).Msg("failed to get lease for address update")
		return
	}

	log.Debug().
		Str("leaseName", lease.Name).
		Interface("existingAnnotations", lease.Annotations).
		Msg("retrieved lease for address update")

	if lease.Annotations == nil {
		log.Debug().Msg("creating new annotations map for lease")
		lease.Annotations = make(map[string]string)
	}

	oldAddress := lease.Annotations[LeaderAddressAnnotation]
	lease.Annotations[LeaderAddressAnnotation] = address

	log.Debug().
		Str("oldAddress", oldAddress).
		Str("newAddress", address).
		Str("annotationKey", LeaderAddressAnnotation).
		Msg("setting leader address annotation")

	_, err = le.client.CoordinationV1().Leases(le.config.LeaseNamespace).Update(ctx, lease, metav1.UpdateOptions{})
	if err != nil {
		log.Warn().Err(err).Msg("failed to update lease with address annotation")
	} else {
		log.Debug().Str("address", address).Msg("updated lease with leader address")
	}
}

// fetchLeaderAddress fetches the leader address from the lease annotation.
func (le *LeaderElector) fetchLeaderAddress(ctx context.Context) {
	log.Debug().
		Str("lease", le.config.LeaseName).
		Str("namespace", le.config.LeaseNamespace).
		Msg("fetching leader address from lease annotation")

	lease, err := le.client.CoordinationV1().Leases(le.config.LeaseNamespace).Get(ctx, le.config.LeaseName, metav1.GetOptions{})
	if err != nil {
		log.Warn().Err(err).Msg("failed to get lease for address fetch")
		return
	}

	log.Debug().
		Str("leaseName", lease.Name).
		Interface("annotations", lease.Annotations).
		Interface("holderIdentity", lease.Spec.HolderIdentity).
		Msg("retrieved lease for address fetch")

	if lease.Annotations != nil {
		if addr, ok := lease.Annotations[LeaderAddressAnnotation]; ok {
			oldAddress := le.leaderAddress
			le.leaderAddress = addr
			log.Debug().
				Str("oldAddress", oldAddress).
				Str("newAddress", addr).
				Str("annotationKey", LeaderAddressAnnotation).
				Msg("fetched leader address from lease")
		} else {
			log.Debug().
				Str("annotationKey", LeaderAddressAnnotation).
				Msg("leader address annotation not found in lease")
		}
	} else {
		log.Debug().Msg("lease has no annotations")
	}
}

// runLeaderHealthCheck periodically checks if the leader is still healthy.
// If this instance is not the leader and the leader appears to be gone,
// it will invoke the onLeaderLost callback.
func (le *LeaderElector) runLeaderHealthCheck(ctx context.Context) {
	ticker := time.NewTicker(le.leaderHealthCheckInterval)
	defer ticker.Stop()

	var consecutiveFailures int
	const maxConsecutiveFailures = 3

	for {
		select {
		case <-ctx.Done():
			log.Debug().Msg("leader health check stopped: context cancelled")
			return
		case <-le.stopCh:
			log.Debug().Msg("leader health check stopped: stop signal received")
			return
		case <-ticker.C:
			// Skip health check if we are the leader
			if le.isLeader {
				consecutiveFailures = 0
				continue
			}

			// Check if there is a leader
			leaderIdentity := le.GetLeader()
			if leaderIdentity == "" {
				consecutiveFailures++
				log.Debug().
					Int("consecutiveFailures", consecutiveFailures).
					Int("maxFailures", maxConsecutiveFailures).
					Msg("no leader detected")

				if consecutiveFailures >= maxConsecutiveFailures {
					log.Warn().
						Int("consecutiveFailures", consecutiveFailures).
						Msg("leader appears to be gone, refreshing lease state")

					// Refresh leader address from lease
					le.refreshLeaderState(ctx)
					consecutiveFailures = 0
				}
				continue
			}

			// Check if the lease is still valid by verifying renew time
			isHealthy, err := le.checkLeaseHealth(ctx)
			if err != nil {
				log.Debug().Err(err).Msg("failed to check lease health")
				consecutiveFailures++
			} else if !isHealthy {
				consecutiveFailures++
				log.Debug().
					Int("consecutiveFailures", consecutiveFailures).
					Int("maxFailures", maxConsecutiveFailures).
					Str("leader", leaderIdentity).
					Msg("leader lease appears stale")
			} else {
				// Reset failures on successful check
				if consecutiveFailures > 0 {
					log.Debug().Msg("leader is healthy, resetting failure counter")
				}
				consecutiveFailures = 0
			}

			// If too many failures, trigger leader lost callback
			if consecutiveFailures >= maxConsecutiveFailures {
				log.Warn().
					Int("consecutiveFailures", consecutiveFailures).
					Str("leader", leaderIdentity).
					Msg("leader appears to be unhealthy, triggering leader lost callback")

				// Clear the stale leader address
				le.leaderAddress = ""

				// Invoke callback if set
				if le.onLeaderLost != nil {
					le.onLeaderLost()
				}

				// Refresh leader state
				le.refreshLeaderState(ctx)
				consecutiveFailures = 0
			}
		}
	}
}

// checkLeaseHealth checks if the current lease is still healthy.
// Returns true if the lease was renewed recently (within 2x lease duration).
func (le *LeaderElector) checkLeaseHealth(ctx context.Context) (bool, error) {
	lease, err := le.client.CoordinationV1().Leases(le.config.LeaseNamespace).Get(ctx, le.config.LeaseName, metav1.GetOptions{})
	if err != nil {
		return false, err
	}

	// Check if holder identity is empty
	if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity == "" {
		log.Debug().Msg("lease has no holder")
		return false, nil
	}

	// Check if renew time is recent
	if lease.Spec.RenewTime == nil {
		log.Debug().Msg("lease has no renew time")
		return false, nil
	}

	renewTime := lease.Spec.RenewTime.Time
	staleDuration := le.config.LeaseDuration * 2
	isStale := time.Since(renewTime) > staleDuration

	log.Debug().
		Str("holder", *lease.Spec.HolderIdentity).
		Time("renewTime", renewTime).
		Dur("timeSinceRenew", time.Since(renewTime)).
		Dur("staleDuration", staleDuration).
		Bool("isStale", isStale).
		Msg("checked lease health")

	return !isStale, nil
}

// refreshLeaderState refreshes the leader state from the lease.
// This updates the leader address and identity.
func (le *LeaderElector) refreshLeaderState(ctx context.Context) {
	log.Debug().Msg("refreshing leader state from lease")

	lease, err := le.client.CoordinationV1().Leases(le.config.LeaseNamespace).Get(ctx, le.config.LeaseName, metav1.GetOptions{})
	if err != nil {
		log.Warn().Err(err).Msg("failed to get lease for state refresh")
		return
	}

	// Update leader address from annotation
	if lease.Annotations != nil {
		if addr, ok := lease.Annotations[LeaderAddressAnnotation]; ok && addr != "" {
			oldAddress := le.leaderAddress
			le.leaderAddress = addr
			log.Debug().
				Str("oldAddress", oldAddress).
				Str("newAddress", addr).
				Msg("refreshed leader address")
		} else {
			le.leaderAddress = ""
			log.Debug().Msg("no leader address in lease annotation")
		}
	} else {
		le.leaderAddress = ""
		log.Debug().Msg("lease has no annotations")
	}

	// Log current leader
	var holder string
	if lease.Spec.HolderIdentity != nil {
		holder = *lease.Spec.HolderIdentity
	}
	log.Debug().
		Str("holder", holder).
		Str("leaderAddress", le.leaderAddress).
		Msg("leader state refreshed")
}

// HasLeader returns true if there is a known leader.
func (le *LeaderElector) HasLeader() bool {
	return le.GetLeader() != "" && le.leaderAddress != ""
}
