package nodemanager

import (
	"context"
	"fmt"
	"sync"

	"github.com/rs/zerolog/log"
)

// ProviderType identifies the power control mechanism.
type ProviderType string

const (
	ProviderTypeHPSwitch    ProviderType = "hp-switch"
	ProviderTypeUnifiSwitch ProviderType = "unifi-switch"
	ProviderTypeWOL         ProviderType = "wol"
)

// DeviceInfo holds information about a managed device.
type DeviceInfo struct {
	Name  string
	Port  int        // PoE port number
	MAC   MACAddress // for WOL
	Group string     // NodeGroup this device belongs to
}

// ProviderConfig holds configuration for a power provider.
type ProviderConfig struct {
	Name     string
	Type     ProviderType
	Address  string // IP address or broadcast address
	Username string
	Password string
	Devices  map[string]DeviceInfo // deviceName -> info
}

// Registry manages power providers and maps devices to their controllers.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]*providerEntry
	devices   map[string]*deviceMapping
	factory   ControllerFactory
}

type providerEntry struct {
	config ProviderConfig
	poe    PoEController
	wol    WOLController
}

type deviceMapping struct {
	providerName string
	device       DeviceInfo
}

// NewRegistry creates a new provider registry with the default controller factory.
func NewRegistry() *Registry {
	return NewRegistryWithFactory(NewControllerFactory())
}

// NewRegistryWithFactory creates a new provider registry with a custom controller factory.
func NewRegistryWithFactory(factory ControllerFactory) *Registry {
	return &Registry{
		providers: make(map[string]*providerEntry),
		devices:   make(map[string]*deviceMapping),
		factory:   factory,
	}
}

// RegisterProvider adds a power provider to the registry.
func (r *Registry) RegisterProvider(cfg ProviderConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry := &providerEntry{config: cfg}

	switch cfg.Type {
	case ProviderTypeHPSwitch, ProviderTypeUnifiSwitch:
		poe, err := r.factory.CreatePoEController(cfg.Type, cfg)
		if err != nil {
			return fmt.Errorf("create poe controller: %w", err)
		}
		entry.poe = poe

	case ProviderTypeWOL:
		entry.wol = r.factory.CreateWOLController(cfg.Address)

	default:
		return fmt.Errorf("unknown provider type: %s", cfg.Type)
	}

	r.providers[cfg.Name] = entry

	// Register device mappings
	for name, dev := range cfg.Devices {
		r.devices[name] = &deviceMapping{
			providerName: cfg.Name,
			device:       dev,
		}
		log.Debug().Str("device", name).Str("group", dev.Group).Str("provider", cfg.Name).Int("port", dev.Port).Msg("registered device")
	}

	log.Info().Str("provider", cfg.Name).Str("type", string(cfg.Type)).Int("devices", len(cfg.Devices)).Msg("registered provider")
	return nil
}

// PowerOn turns on a device by name.
func (r *Registry) PowerOn(ctx context.Context, deviceName string) error {
	r.mu.RLock()
	mapping, ok := r.devices[deviceName]
	if !ok {
		r.mu.RUnlock()
		return fmt.Errorf("unknown device: %s", deviceName)
	}
	entry := r.providers[mapping.providerName]
	r.mu.RUnlock()

	switch entry.config.Type {
	case ProviderTypeHPSwitch, ProviderTypeUnifiSwitch:
		log.Info().Str("device", deviceName).Int("port", mapping.device.Port).Msg("enabling PoE")
		return entry.poe.SetPortPoE(ctx, mapping.device.Port, true)
	case ProviderTypeWOL:
		log.Info().Str("device", deviceName).Str("mac", mapping.device.MAC.String()).Msg("sending WOL")
		return entry.wol.Wake(ctx, mapping.device.MAC)
	default:
		return fmt.Errorf("unsupported provider type for power on")
	}
}

// PowerOff turns off a device by name.
func (r *Registry) PowerOff(ctx context.Context, deviceName string) error {
	r.mu.RLock()
	mapping, ok := r.devices[deviceName]
	if !ok {
		r.mu.RUnlock()
		return fmt.Errorf("unknown device: %s", deviceName)
	}
	entry := r.providers[mapping.providerName]
	r.mu.RUnlock()

	switch entry.config.Type {
	case ProviderTypeHPSwitch, ProviderTypeUnifiSwitch:
		log.Info().Str("device", deviceName).Int("port", mapping.device.Port).Msg("disabling PoE")
		return entry.poe.SetPortPoE(ctx, mapping.device.Port, false)
	case ProviderTypeWOL:
		log.Warn().Str("device", deviceName).Msg("WOL cannot power off devices")
		return nil
	default:
		return fmt.Errorf("unsupported provider type for power off")
	}
}

// DeviceGroup returns the group name for a device.
func (r *Registry) DeviceGroup(deviceName string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if m, ok := r.devices[deviceName]; ok {
		return m.device.Group
	}
	return ""
}

// DevicesInGroup returns all device names in the given group.
func (r *Registry) DevicesInGroup(group string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var result []string
	for name, m := range r.devices {
		if m.device.Group == group {
			result = append(result, name)
		}
	}
	return result
}

// AllDevices returns all registered device names.
func (r *Registry) AllDevices() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]string, 0, len(r.devices))
	for name := range r.devices {
		result = append(result, name)
	}
	return result
}

// AllGroups returns all unique group names.
func (r *Registry) AllGroups() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	groups := make(map[string]struct{})
	for _, m := range r.devices {
		if m.device.Group != "" {
			groups[m.device.Group] = struct{}{}
		}
	}

	result := make([]string, 0, len(groups))
	for g := range groups {
		result = append(result, g)
	}
	return result
}

// Clear removes all registered providers and devices.
func (r *Registry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.providers = make(map[string]*providerEntry)
	r.devices = make(map[string]*deviceMapping)

	log.Info().Msg("registry cleared")
}

// UpdateDevice updates a single device's configuration.
func (r *Registry) UpdateDevice(deviceName string, info DeviceInfo, providerName string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.devices[deviceName] = &deviceMapping{
		providerName: providerName,
		device:       info,
	}
}

// RemoveDevice removes a device from the registry.
func (r *Registry) RemoveDevice(deviceName string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.devices, deviceName)
}

// HasProvider checks if a provider is registered.
func (r *Registry) HasProvider(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	_, ok := r.providers[name]
	return ok
}

// GetDevicePoEState returns the current PoE enabled state for a device.
// Returns (enabled, nil) for PoE devices, or (false, error) if the device
// doesn't support PoE state queries (e.g., WOL devices).
func (r *Registry) GetDevicePoEState(ctx context.Context, deviceName string) (bool, error) {
	r.mu.RLock()
	mapping, ok := r.devices[deviceName]
	if !ok {
		r.mu.RUnlock()
		return false, fmt.Errorf("unknown device: %s", deviceName)
	}
	entry := r.providers[mapping.providerName]
	r.mu.RUnlock()

	switch entry.config.Type {
	case ProviderTypeHPSwitch, ProviderTypeUnifiSwitch:
		return entry.poe.GetPortPoE(ctx, mapping.device.Port)
	case ProviderTypeWOL:
		return false, fmt.Errorf("WOL devices don't support PoE state queries")
	default:
		return false, fmt.Errorf("unsupported provider type for PoE state query")
	}
}

// DeviceMapping returns the device info and provider name for a device.
func (r *Registry) DeviceMapping(deviceName string) (DeviceInfo, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	mapping, ok := r.devices[deviceName]
	if !ok {
		return DeviceInfo{}, "", false
	}
	return mapping.device, mapping.providerName, true
}

// ProviderType returns the type of the provider for a device.
func (r *Registry) ProviderTypeFor(deviceName string) (ProviderType, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	mapping, ok := r.devices[deviceName]
	if !ok {
		return "", false
	}
	entry, ok := r.providers[mapping.providerName]
	if !ok {
		return "", false
	}
	return entry.config.Type, true
}
