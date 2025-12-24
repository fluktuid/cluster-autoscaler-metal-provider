package server

// Config holds the main application configuration loaded from YAML.
type Config struct {
	// NodeGroups defines settings for each node group
	NodeGroups map[string]NodeGroupConfig `yaml:"nodeGroups"`
	// Devices is a list of power providers (switches, WOL broadcasters)
	Devices []ProviderConfig `yaml:"devices"`
}

// NodeGroupConfig holds settings for a node group.
type NodeGroupConfig struct {
	MinSize int `yaml:"min"`
	MaxSize int `yaml:"max"`
	// Devices allows defining WOL devices directly in the node group.
	// These will be registered with an auto-generated WOL provider.
	Devices []WOLDeviceConfig `yaml:"devices,omitempty"`
	// BroadcastAddress is the broadcast address for WOL packets.
	// Defaults to 255.255.255.255 if not specified.
	BroadcastAddress string `yaml:"broadcastAddress,omitempty"`
	// Template defines the default node template for all instances in this group.
	// Can be overridden per-instance in the Instances map.
	Template NodeTemplateConfig `yaml:"template,omitempty"`
	// Instances allows defining per-instance node templates.
	// Key is the instance/device name, value is the template config.
	// If not defined, the group-level Template is used.
	Instances map[string]NodeTemplateConfig `yaml:"instances,omitempty"`
}

// NodeTemplateConfig defines the resource configuration for a node template.
// Used by cluster-autoscaler to understand node capacity.
type NodeTemplateConfig struct {
	// Labels to apply to the template node
	Labels map[string]string `yaml:"labels,omitempty"`
	// Capacity defines the total resources of the node
	Capacity ResourceConfig `yaml:"capacity,omitempty"`
	// Allocatable defines the allocatable resources (defaults to capacity if not set)
	Allocatable ResourceConfig `yaml:"allocatable,omitempty"`
	// Architecture of the node (e.g., "amd64", "arm64"). Defaults to "arm64"
	Architecture string `yaml:"architecture,omitempty"`
	// OperatingSystem of the node (e.g., "linux", "windows"). Defaults to "linux"
	OperatingSystem string `yaml:"operatingSystem,omitempty"`
}

// ResourceConfig defines resource quantities for a node.
type ResourceConfig struct {
	// CPU in cores or millicores (e.g., "4" or "4000m")
	CPU string `yaml:"cpu,omitempty"`
	// Memory in bytes or with suffix (e.g., "8Gi", "8192Mi")
	Memory string `yaml:"memory,omitempty"`
	// Pods is the maximum number of pods the node can run
	Pods string `yaml:"pods,omitempty"`
	// EphemeralStorage in bytes or with suffix (e.g., "100Gi")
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
// This matches the ConfigMap format.
type ProviderConfig struct {
	Name        string               `yaml:"name"`
	IP          string               `yaml:"ip"`
	Type        string               `yaml:"type"`
	Credentials CredentialsConfig    `yaml:"credentials"`
	Devices     map[int]DeviceConfig `yaml:"devices"` // port -> device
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
