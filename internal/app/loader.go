package app

import (
	"fmt"
	"os"
	"strconv"

	"github.com/rs/zerolog/log"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodemanager"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/observability"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/store"
)

// Loader handles loading configuration into the registry and store.
type Loader struct {
	registry  *nodemanager.Registry
	nodeStore *store.NodeStore
	metrics   *observability.Metrics
}

// NewLoader creates a new configuration loader.
func NewLoader(registry *nodemanager.Registry, nodeStore *store.NodeStore, metrics *observability.Metrics) *Loader {
	return &Loader{
		registry:  registry,
		nodeStore: nodeStore,
		metrics:   metrics,
	}
}

// Load applies the configuration to the registry and store.
func (l *Loader) Load(cfg config.AppConfig) error {
	// Register WOL devices from NodeGroups first
	if err := l.loadNodeGroupWOLDevices(cfg); err != nil {
		return fmt.Errorf("load node group WOL devices: %w", err)
	}

	// Register devices from provider configs
	if err := l.loadProviders(cfg); err != nil {
		return fmt.Errorf("load providers: %w", err)
	}

	// Register node groups
	l.registerNodeGroups(cfg)

	// Update metrics
	l.updateMetrics()

	return nil
}

// Reload updates the configuration with changes.
func (l *Loader) Reload(cfg config.AppConfig) error {
	log.Info().Msg("applying configuration changes")

	// Track which providers and devices are in the new config
	newProviders := make(map[string]bool)
	newDevices := make(map[string]bool)

	// Process WOL devices from NodeGroups
	for groupName, groupCfg := range cfg.NodeGroups {
		if len(groupCfg.Devices) == 0 {
			continue
		}

		providerName := fmt.Sprintf("wol-%s", groupName)
		newProviders[providerName] = true

		if !l.registry.HasProvider(providerName) {
			providerCfg := l.buildNodeGroupWOLProvider(groupName, groupCfg)
			if err := l.registry.RegisterProvider(providerCfg); err != nil {
				log.Error().Err(err).Str("group", groupName).Msg("failed to register WOL provider during reload")
				continue
			}
		}

		// Update device mappings
		for _, dev := range groupCfg.Devices {
			mac, err := nodemanager.ParseMAC(dev.MAC)
			if err != nil {
				continue
			}
			l.registry.UpdateDevice(dev.Name, nodemanager.DeviceInfo{
				Name:  dev.Name,
				MAC:   mac,
				Group: groupName,
			}, providerName)
			newDevices[dev.Name] = true
		}
	}

	// Register/update providers from providers section
	for _, provider := range cfg.Providers {
		newProviders[provider.Name] = true

		if !l.registry.HasProvider(provider.Name) {
			providerCfg := l.buildProviderConfig(provider)
			if err := l.registry.RegisterProvider(providerCfg); err != nil {
				log.Error().Err(err).Str("provider", provider.Name).Msg("failed to register provider during reload")
				continue
			}
		}

		// Update device mappings
		for portStr, dev := range provider.Devices {
			portInt, err := strconv.Atoi(portStr)
			if err != nil {
				log.Warn().Err(err).Str("port", portStr).Msg("invalid port number, skipping device")
				continue
			}
			mac, _ := nodemanager.ParseMAC(dev.MAC)
			group := dev.Group
			if group == "" {
				group = "default"
			}
			l.registry.UpdateDevice(dev.Name, nodemanager.DeviceInfo{
				Name:  dev.Name,
				Port:  portInt,
				MAC:   mac,
				Group: group,
			}, provider.Name)
			newDevices[dev.Name] = true
		}
	}

	// Update node groups
	newGroups := make(map[string]bool)
	for _, group := range l.registry.AllGroups() {
		newGroups[group] = true
		devices := l.registry.DevicesInGroup(group)

		groupCfg, ok := cfg.NodeGroups[group]
		minSize := 0
		maxSize := len(devices)
		if ok {
			minSize = groupCfg.MinSize
			maxSize = groupCfg.MaxSize
		}

		l.nodeStore.UpdateGroup(group, devices, minSize, maxSize)
	}

	// Remove groups that no longer exist
	for _, existingGroup := range l.nodeStore.GroupIDs() {
		if !newGroups[existingGroup] {
			l.nodeStore.RemoveGroup(existingGroup)
		}
	}

	// Update metrics
	l.updateMetrics()

	log.Info().
		Int("providers", len(newProviders)).
		Int("devices", len(newDevices)).
		Int("groups", len(newGroups)).
		Msg("configuration reload complete")

	return nil
}

func (l *Loader) loadNodeGroupWOLDevices(cfg config.AppConfig) error {
	for groupName, groupCfg := range cfg.NodeGroups {
		if len(groupCfg.Devices) == 0 {
			continue
		}

		providerCfg := l.buildNodeGroupWOLProvider(groupName, groupCfg)

		if len(providerCfg.Devices) > 0 {
			if err := l.registry.RegisterProvider(providerCfg); err != nil {
				log.Error().Err(err).Str("group", groupName).Msg("failed to register WOL provider for group")
			} else {
				log.Info().Str("group", groupName).Int("devices", len(providerCfg.Devices)).Msg("registered WOL devices from node group")
			}
		}
	}
	return nil
}

func (l *Loader) buildNodeGroupWOLProvider(groupName string, groupCfg config.NodeGroupConfig) nodemanager.ProviderConfig {
	broadcastAddr := groupCfg.BroadcastAddress
	if broadcastAddr == "" {
		broadcastAddr = "255.255.255.255"
	}

	providerCfg := nodemanager.ProviderConfig{
		Name:    fmt.Sprintf("wol-%s", groupName),
		Type:    nodemanager.ProviderTypeWOL,
		Address: broadcastAddr,
		Devices: make(map[string]nodemanager.DeviceInfo),
	}

	for i, dev := range groupCfg.Devices {
		mac, err := nodemanager.ParseMAC(dev.MAC)
		if err != nil {
			log.Warn().Err(err).Str("device", dev.Name).Str("mac", dev.MAC).Msg("invalid MAC address, skipping device")
			continue
		}
		providerCfg.Devices[dev.Name] = nodemanager.DeviceInfo{
			Name:  dev.Name,
			Port:  i,
			MAC:   mac,
			Group: groupName,
		}
	}

	return providerCfg
}

func (l *Loader) loadProviders(cfg config.AppConfig) error {
	for _, provider := range cfg.Providers {
		providerCfg := l.buildProviderConfig(provider)

		if err := l.registry.RegisterProvider(providerCfg); err != nil {
			return fmt.Errorf("register provider %s: %w", provider.Name, err)
		}
	}
	return nil
}

func (l *Loader) buildProviderConfig(provider config.ProviderConfig) nodemanager.ProviderConfig {
	// Support "aruba" as alias for "hp-switch" (README example uses type: "aruba")
	providerType := provider.Type
	if providerType == "aruba" {
		providerType = "hp-switch"
	}
	username := provider.Credentials.Username
	password := provider.Credentials.Password
	// Allow credentials from environment (e.g. Kubernetes secret mounted as env)
	if username == "" {
		username = os.Getenv("METAL_PROVIDER_USERNAME")
	}
	if password == "" {
		password = os.Getenv("METAL_PROVIDER_PASSWORD")
	}
	providerCfg := nodemanager.ProviderConfig{
		Name:     provider.Name,
		Type:     nodemanager.ProviderType(providerType),
		Address:  provider.IP,
		Username: username,
		Password: password,
		Devices:  make(map[string]nodemanager.DeviceInfo),
	}

	for portStr, dev := range provider.Devices {
		portInt, err := strconv.Atoi(portStr)
		if err != nil {
			log.Warn().Err(err).Str("port", portStr).Msg("invalid port number, skipping device")
			continue
		}
		mac, _ := nodemanager.ParseMAC(dev.MAC)
		group := dev.Group
		if group == "" {
			group = "default"
		}
		providerCfg.Devices[dev.Name] = nodemanager.DeviceInfo{
			Name:  dev.Name,
			Port:  portInt,
			MAC:   mac,
			Group: group,
		}
	}

	return providerCfg
}

func (l *Loader) registerNodeGroups(cfg config.AppConfig) {
	for _, group := range l.registry.AllGroups() {
		devices := l.registry.DevicesInGroup(group)

		groupCfg, ok := cfg.NodeGroups[group]
		minSize := 0
		maxSize := len(devices)
		if ok {
			minSize = groupCfg.MinSize
			maxSize = groupCfg.MaxSize
		}

		l.nodeStore.RegisterGroup(group, devices, minSize, maxSize)
	}
}

func (l *Loader) updateMetrics() {
	if l.metrics == nil {
		return
	}

	for _, group := range l.registry.AllGroups() {
		devices := l.registry.DevicesInGroup(group)
		l.metrics.UpdateNodeGroupSize(group, len(devices))
	}
}
