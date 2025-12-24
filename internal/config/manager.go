package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog/log"
	yaml "sigs.k8s.io/yaml/goyaml.v3"
)

// ReloadCallback is called when configuration is reloaded.
type ReloadCallback func(cfg AppConfig) error

// Manager handles configuration loading, parsing, and watching.
type Manager struct {
	mu        sync.RWMutex
	path      string
	config    AppConfig
	callbacks []ReloadCallback
	watcher   *fsnotify.Watcher
	stopCh    chan struct{}
}

// NewManager creates a new configuration manager.
func NewManager(path string) (*Manager, error) {
	m := &Manager{
		path:   path,
		config: DefaultConfig(),
		stopCh: make(chan struct{}),
	}

	// Load initial config
	if err := m.load(); err != nil {
		return nil, fmt.Errorf("initial config load: %w", err)
	}

	return m, nil
}

// Config returns the current configuration.
func (m *Manager) Config() AppConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config
}

// SetConfig updates the current configuration.
func (m *Manager) SetConfig(cfg AppConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.config = cfg
}

// OnReload registers a callback to be called when config is reloaded.
func (m *Manager) OnReload(cb ReloadCallback) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.callbacks = append(m.callbacks, cb)
}

// Start begins watching the config file for changes.
func (m *Manager) Start() error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("create fsnotify watcher: %w", err)
	}
	m.watcher = watcher

	// Watch the directory containing the config file
	// This handles ConfigMap mounts in Kubernetes which use symlinks
	dir := filepath.Dir(m.path)
	if err := watcher.Add(dir); err != nil {
		watcher.Close()
		return fmt.Errorf("watch directory %s: %w", dir, err)
	}

	go m.watchLoop()

	log.Info().Str("path", m.path).Str("dir", dir).Msg("started config file watcher")
	return nil
}

// Stop stops watching the config file.
func (m *Manager) Stop() {
	close(m.stopCh)
	if m.watcher != nil {
		m.watcher.Close()
	}
}

// Reload manually reloads the configuration.
func (m *Manager) Reload() error {
	return m.reload()
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.path)
	if err != nil {
		return fmt.Errorf("read config file: %w", err)
	}

	// Start with defaults
	cfg := DefaultConfig()

	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parse config file: %w", err)
	}

	// Handle legacy 'devices' field
	if len(cfg.Devices) > 0 && len(cfg.Providers) == 0 {
		cfg.Providers = cfg.Devices
		cfg.Devices = nil
	}

	m.mu.Lock()
	m.config = cfg
	m.mu.Unlock()

	return nil
}

func (m *Manager) reload() error {
	log.Info().Str("path", m.path).Msg("reloading configuration")

	if err := m.load(); err != nil {
		log.Error().Err(err).Msg("failed to reload config")
		return err
	}

	cfg := m.Config()

	m.mu.RLock()
	callbacks := make([]ReloadCallback, len(m.callbacks))
	copy(callbacks, m.callbacks)
	m.mu.RUnlock()

	for _, cb := range callbacks {
		if err := cb(cfg); err != nil {
			log.Error().Err(err).Msg("config reload callback failed")
		}
	}

	log.Info().Msg("configuration reloaded successfully")
	return nil
}

func (m *Manager) watchLoop() {
	filename := filepath.Base(m.path)

	for {
		select {
		case <-m.stopCh:
			return

		case event, ok := <-m.watcher.Events:
			if !ok {
				return
			}

			// Check if this event is for our config file
			eventFilename := filepath.Base(event.Name)

			// In Kubernetes, ConfigMaps are mounted as symlinks
			// The actual file update happens when ..data symlink is updated
			isConfigFile := eventFilename == filename
			isDataSymlink := eventFilename == "..data"

			if !isConfigFile && !isDataSymlink {
				continue
			}

			// Only reload on create or write events
			if event.Op&(fsnotify.Create|fsnotify.Write) == 0 {
				continue
			}

			log.Debug().
				Str("file", event.Name).
				Str("op", event.Op.String()).
				Msg("config file change detected")

			_ = m.reload()

		case err, ok := <-m.watcher.Errors:
			if !ok {
				return
			}
			log.Error().Err(err).Msg("config watcher error")
		}
	}
}

// ApplyEnvironmentOverrides applies environment variable overrides to the config.
func (m *Manager) ApplyEnvironmentOverrides() {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Server overrides
	if v := os.Getenv("METALPROVIDER_PORT"); v != "" {
		var port int
		if _, err := fmt.Sscanf(v, "%d", &port); err == nil {
			m.config.Server.Port = port
		}
	}

	if v := os.Getenv("METALPROVIDER_DEBUG"); v == "true" || v == "1" {
		m.config.Server.Debug = true
	}

	// Kubernetes overrides
	if v := os.Getenv("KUBECONFIG"); v != "" && m.config.Kubernetes.Kubeconfig == "" {
		m.config.Kubernetes.Kubeconfig = v
	}

	// Observability overrides
	if v := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); v != "" {
		m.config.Observability.Tracing.Endpoint = v
		m.config.Observability.Tracing.Enabled = true
	}

	if v := os.Getenv("OTEL_SERVICE_NAME"); v != "" {
		m.config.Observability.Tracing.ServiceName = v
	}

	// Metrics port override
	if v := os.Getenv("METRICS_PORT"); v != "" {
		var port int
		if _, err := fmt.Sscanf(v, "%d", &port); err == nil {
			m.config.Observability.Metrics.Port = port
		}
	}
}
