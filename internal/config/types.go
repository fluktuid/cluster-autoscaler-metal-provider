// Package config provides configuration loading, parsing and watching.
package config

import "time"

// AppConfig is the root configuration structure that includes all settings.
// This can be loaded from a config file (ConfigMap) or overridden via environment variables.
type AppConfig struct {
	// Server configuration (single-cluster mode)
	Server ServerConfig `yaml:"server"`

	// Kubernetes configuration (single-cluster mode)
	Kubernetes KubernetesConfig `yaml:"kubernetes"`

	// NodeManager configuration (PoE checker, boot retries, etc.)
	NodeManager NodeManagerConfig `yaml:"nodeManager"`

	// Observability configuration (metrics, tracing)
	Observability ObservabilityConfig `yaml:"observability"`

	// NodeGroups defines settings for each node group (single-cluster mode)
	NodeGroups map[string]NodeGroupConfig `yaml:"nodeGroups"`

	// Providers is a list of power providers (switches, WOL broadcasters)
	Providers []ProviderConfig `yaml:"providers"`

	// Clusters defines multiple clusters for multi-cluster mode.
	// When set, Server/Kubernetes/NodeGroups above are ignored in favor
	// of per-cluster settings. Providers are shared across all clusters.
	Clusters []ClusterConfig `yaml:"clusters,omitempty"`
}

// IsMultiCluster returns true if multi-cluster mode is configured.
func (c AppConfig) IsMultiCluster() bool {
	return len(c.Clusters) > 0
}

// ClusterConfig holds the configuration for a single cluster in multi-cluster mode.
type ClusterConfig struct {
	// Name is a unique identifier for this cluster.
	Name string `yaml:"name"`

	// Priority determines which cluster gets nodes first when contending
	// for shared devices. Higher values mean higher priority.
	Priority int `yaml:"priority"`

	// Port for this cluster's gRPC server.
	Port int `yaml:"port"`

	// Kubernetes configuration for this cluster.
	Kubernetes KubernetesConfig `yaml:"kubernetes"`

	// Bootstrap configuration for node lifecycle management.
	Bootstrap BootstrapConfig `yaml:"bootstrap,omitempty"`

	// NodeGroups defines settings for each node group in this cluster.
	// Devices may overlap with other clusters (shared node pool).
	NodeGroups map[string]NodeGroupConfig `yaml:"nodeGroups"`
}

// BootstrapConfig holds settings for node bootstrap/reset lifecycle hooks.
type BootstrapConfig struct {
	// GRPC configuration for gRPC-based bootstrap/reset.
	GRPC GRPCBootstrapConfig `yaml:"grpc,omitempty"`
	// Webhook configuration for HTTP-based bootstrap/reset.
	Webhook WebhookBootstrapConfig `yaml:"webhook,omitempty"`
}

// GRPCBootstrapConfig holds connection settings for bootstrap/reset over gRPC.
type GRPCBootstrapConfig struct {
	// Target is the gRPC service address, for example host:port.
	Target string `yaml:"target,omitempty"`
	// Insecure disables TLS for the bootstrap gRPC connection.
	Insecure bool `yaml:"insecure,omitempty"`
	// Timeout is the default timeout for bootstrap/reset RPCs.
	Timeout time.Duration `yaml:"timeout,omitempty"`
}

// WebhookBootstrapConfig holds webhook URLs for bootstrap/reset.
type WebhookBootstrapConfig struct {
	// JoinURL is called (POST) when a node needs to join this cluster.
	JoinURL string `yaml:"joinURL,omitempty"`
	// ResetURL is called (POST) when a node needs to leave this cluster.
	ResetURL string `yaml:"resetURL,omitempty"`
	// Headers are additional HTTP headers sent with webhook requests.
	Headers map[string]string `yaml:"headers,omitempty"`
	// Timeout for webhook HTTP requests. Defaults to 5 minutes.
	Timeout time.Duration `yaml:"timeout,omitempty"`
}

// WorkloadPriorityConfig holds settings for workload-based priority tie-breaking.
type WorkloadPriorityConfig struct {
	// Enabled enables workload-based priority when cluster priorities are equal.
	Enabled bool `yaml:"enabled"`
	// RefreshInterval is how often to re-evaluate pending workload priorities.
	RefreshInterval time.Duration `yaml:"refreshInterval"`
}

// ServerConfig holds gRPC server settings.
type ServerConfig struct {
	// Port for gRPC server
	Port int `yaml:"port"`
	// Debug enables debug logging
	Debug bool `yaml:"debug"`
}

// KubernetesConfig holds Kubernetes-related settings.
type KubernetesConfig struct {
	// Kubeconfig path (empty for in-cluster)
	Kubeconfig string `yaml:"kubeconfig"`
	// DrainNodes enables draining nodes before power off
	DrainNodes bool `yaml:"drainNodes" default:"true"`
	// ForceRemove forces node removal even if pods cannot be evicted gracefully
	ForceRemove bool `yaml:"forceRemove"`
	// LeaderElection configuration
	LeaderElection LeaderElectionConfig `yaml:"leaderElection"`
}

// LeaderElectionConfig holds leader election settings for HA.
type LeaderElectionConfig struct {
	// Enabled enables leader election
	Enabled bool `yaml:"enabled"`
	// LeaseName is the name of the lease resource
	LeaseName string `yaml:"leaseName"`
	// LeaseNamespace is the namespace for the lease (defaults to pod namespace)
	LeaseNamespace string `yaml:"leaseNamespace"`
	// LeaseDuration is how long the lease is held
	LeaseDuration time.Duration `yaml:"leaseDuration"`
	// RenewDeadline is the deadline for renewing the lease
	RenewDeadline time.Duration `yaml:"renewDeadline"`
	// RetryPeriod is the period between retry attempts
	RetryPeriod time.Duration `yaml:"retryPeriod"`
}

// NodeManagerConfig holds node power management settings.
type NodeManagerConfig struct {
	// PoEChecker configuration
	PoEChecker PoECheckerConfig `yaml:"poeChecker"`
	// BootRetry configuration
	BootRetry BootRetryConfig `yaml:"bootRetry"`
	// Fallback replaces devices that fail to register and become Ready.
	Fallback FallbackConfig `yaml:"fallback"`
}

// FallbackConfig configures durable, single-cluster boot fallback.
// Automatic shutdown of a never-registered device requires an external fencing guarantee.
type FallbackConfig struct {
	Enabled                   bool          `yaml:"enabled"`
	Interval                  time.Duration `yaml:"interval"`
	BootTimeout               time.Duration `yaml:"bootTimeout"`
	ReadyDuration             time.Duration `yaml:"readyDuration"`
	Cooldown                  time.Duration `yaml:"cooldown"`
	MaxAttempts               int           `yaml:"maxAttempts"`
	StateConfigMap            string        `yaml:"stateConfigMap"`
	AllowUnregisteredPowerOff bool          `yaml:"allowUnregisteredPowerOff"`
}

// PoECheckerConfig holds PoE state checking settings.
type PoECheckerConfig struct {
	// Enabled enables periodic PoE state checking
	Enabled bool `yaml:"enabled"`
	// Interval between checks
	Interval time.Duration `yaml:"interval"`
}

// BootRetryConfig holds boot retry settings.
type BootRetryConfig struct {
	// Timeout is how long to wait for a node to boot
	Timeout time.Duration `yaml:"timeout"`
	// MaxRetries is the maximum number of boot retries
	MaxRetries int `yaml:"maxRetries"`
	// RetryInterval is the minimum time between retries
	RetryInterval time.Duration `yaml:"retryInterval"`
}

// ObservabilityConfig holds metrics and tracing settings.
type ObservabilityConfig struct {
	// Metrics configuration
	Metrics MetricsConfig `yaml:"metrics"`
	// Tracing configuration
	Tracing TracingConfig `yaml:"tracing"`
}

// MetricsConfig holds Prometheus metrics settings.
type MetricsConfig struct {
	// Enabled enables the metrics endpoint
	Enabled bool `yaml:"enabled"`
	// Port for the metrics HTTP server
	Port int `yaml:"port"`
	// Path for the metrics endpoint
	Path string `yaml:"path"`
}

// TracingConfig holds OpenTelemetry tracing settings.
type TracingConfig struct {
	// Enabled enables OpenTelemetry tracing
	Enabled bool `yaml:"enabled"`
	// Endpoint is the OTLP exporter endpoint
	Endpoint string `yaml:"endpoint"`
	// ServiceName is the service name for traces
	ServiceName string `yaml:"serviceName"`
	// SampleRate is the sampling rate (0.0-1.0)
	SampleRate float64 `yaml:"sampleRate"`
	// Insecure disables TLS for the exporter
	Insecure bool `yaml:"insecure"`
}

// NodeGroupConfig holds settings for a node group.
type NodeGroupConfig struct {
	MinSize int `yaml:"min"`
	MaxSize int `yaml:"max"`
	// Devices allows defining WOL devices directly in the node group.
	Devices []WOLDeviceConfig `yaml:"devices,omitempty"`
	// BroadcastAddress is the broadcast address for WOL packets.
	BroadcastAddress string `yaml:"broadcastAddress,omitempty"`
	// Template defines the default node template for all instances in this group.
	Template NodeTemplateConfig `yaml:"template,omitempty"`
	// Instances allows defining per-instance node templates.
	Instances map[string]NodeTemplateConfig `yaml:"instances,omitempty"`
}

// NodeTemplateConfig defines the resource configuration for a node template.
type NodeTemplateConfig struct {
	// Labels to apply to the template node
	Labels map[string]string `yaml:"labels,omitempty"`
	// Capacity defines the total resources of the node
	Capacity ResourceConfig `yaml:"capacity,omitempty"`
	// Allocatable defines the allocatable resources
	Allocatable ResourceConfig `yaml:"allocatable,omitempty"`
	// Architecture of the node (e.g., "amd64", "arm64")
	Architecture string `yaml:"architecture,omitempty"`
	// OperatingSystem of the node (e.g., "linux", "windows")
	OperatingSystem string `yaml:"operatingSystem,omitempty"`
}

// ResourceConfig defines resource quantities for a node.
type ResourceConfig struct {
	CPU              string `yaml:"cpu,omitempty"`
	Memory           string `yaml:"memory,omitempty"`
	Pods             string `yaml:"pods,omitempty"`
	EphemeralStorage string `yaml:"ephemeralStorage,omitempty"`
}

// HasResources returns true if any resource is configured.
func (r ResourceConfig) HasResources() bool {
	return r.CPU != "" || r.Memory != "" || r.Pods != "" || r.EphemeralStorage != ""
}

// WOLDeviceConfig represents a Wake-on-LAN device in a node group.
type WOLDeviceConfig struct {
	Name string `yaml:"name"`
	MAC  string `yaml:"mac"`
}

// ProviderConfig represents a power provider from the config file.
type ProviderConfig struct {
	Name        string                  `yaml:"name"`
	IP          string                  `yaml:"ip"`
	Type        string                  `yaml:"type"`
	Credentials CredentialsConfig       `yaml:"credentials"`
	Devices     map[string]DeviceConfig `yaml:"devices"` // port -> device
}

// CredentialsConfig holds authentication credentials.
type CredentialsConfig struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

// DeviceConfig represents a device attached to a port.
type DeviceConfig struct {
	Name  string `yaml:"name"`
	MAC   string `yaml:"mac,omitempty"`
	Group string `yaml:"group,omitempty"`
}

// DefaultConfig returns a configuration with sensible defaults.
func DefaultConfig() AppConfig {
	return AppConfig{
		Server: ServerConfig{
			Port:  50051,
			Debug: false,
		},
		Kubernetes: KubernetesConfig{
			DrainNodes:  true,
			ForceRemove: false,
			LeaderElection: LeaderElectionConfig{
				Enabled:       false,
				LeaseName:     "cluster-autoscaler-metal-provider",
				LeaseDuration: 15 * time.Second,
				RenewDeadline: 10 * time.Second,
				RetryPeriod:   2 * time.Second,
			},
		},
		NodeManager: NodeManagerConfig{
			PoEChecker: PoECheckerConfig{
				Enabled:  true,
				Interval: 60 * time.Second,
			},
			BootRetry: BootRetryConfig{
				Timeout:       5 * time.Minute,
				MaxRetries:    3,
				RetryInterval: 2 * time.Minute,
			},
			Fallback: FallbackConfig{
				Interval:       time.Minute,
				BootTimeout:    5 * time.Minute,
				ReadyDuration:  time.Minute,
				Cooldown:       time.Hour,
				MaxAttempts:    3,
				StateConfigMap: "metal-provider-fallback-state",
			},
		},
		Observability: ObservabilityConfig{
			Metrics: MetricsConfig{
				Enabled: true,
				Port:    9090,
				Path:    "/metrics",
			},
			Tracing: TracingConfig{
				Enabled:     false,
				ServiceName: "cluster-autoscaler-metal-provider",
				SampleRate:  0.1,
				Insecure:    false,
			},
		},
		NodeGroups: make(map[string]NodeGroupConfig),
		Providers:  []ProviderConfig{},
	}
}
