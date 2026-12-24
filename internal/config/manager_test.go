package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestConfig(t *testing.T, path, contents string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config file: %v", err)
	}
}

func newTestManager(t *testing.T, contents string) (*Manager, string) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeTestConfig(t, path, contents)

	manager, err := NewManager(path)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}

	return manager, path
}

func TestNewManagerMergesDefaults(t *testing.T) {
	manager, _ := newTestManager(t, "server:\n  debug: true\nkubernetes:\n  forceRemove: true\n")

	cfg := manager.Config()
	if !cfg.Server.Debug {
		t.Fatal("Server.Debug = false, want true")
	}
	if cfg.Server.Port != 50051 {
		t.Fatalf("Server.Port = %d, want 50051", cfg.Server.Port)
	}
	if !cfg.Kubernetes.DrainNodes {
		t.Fatal("Kubernetes.DrainNodes = false, want true")
	}
	if !cfg.Kubernetes.ForceRemove {
		t.Fatal("Kubernetes.ForceRemove = false, want true")
	}
	if !cfg.NodeManager.PoEChecker.Enabled {
		t.Fatal("NodeManager.PoEChecker.Enabled = false, want true")
	}
	if cfg.Observability.Metrics.Port != 9090 {
		t.Fatalf("Observability.Metrics.Port = %d, want 9090", cfg.Observability.Metrics.Port)
	}
}

func TestManagerReloadInvokesCallbacks(t *testing.T) {
	manager, path := newTestManager(t, "server:\n  port: 50051\n")

	reloads := make(chan AppConfig, 1)
	manager.OnReload(func(cfg AppConfig) error {
		reloads <- cfg
		return nil
	})

	writeTestConfig(t, path, "server:\n  port: 51000\n")

	if err := manager.Reload(); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}

	select {
	case cfg := <-reloads:
		if cfg.Server.Port != 51000 {
			t.Fatalf("callback Server.Port = %d, want 51000", cfg.Server.Port)
		}
	default:
		t.Fatal("expected reload callback to be invoked")
	}

	if manager.Config().Server.Port != 51000 {
		t.Fatalf("Config().Server.Port = %d, want 51000", manager.Config().Server.Port)
	}
	if manager.Config().Kubernetes.DrainNodes != DefaultConfig().Kubernetes.DrainNodes {
		t.Fatal("Reload() did not preserve default Kubernetes values")
	}
}

func TestManagerApplyEnvironmentOverrides(t *testing.T) {
	t.Setenv("GRPCPROVIDER_PORT", "61000")
	t.Setenv("GRPCPROVIDER_DEBUG", "1")
	t.Setenv("KUBECONFIG", "/tmp/from-env")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://otel-collector:4317")
	t.Setenv("OTEL_SERVICE_NAME", "metal-provider-test")
	t.Setenv("METRICS_PORT", "9200")

	manager, _ := newTestManager(t, "{}\n")
	manager.ApplyEnvironmentOverrides()

	cfg := manager.Config()
	if cfg.Server.Port != 61000 {
		t.Fatalf("Server.Port = %d, want 61000", cfg.Server.Port)
	}
	if !cfg.Server.Debug {
		t.Fatal("Server.Debug = false, want true")
	}
	if cfg.Kubernetes.Kubeconfig != "/tmp/from-env" {
		t.Fatalf("Kubernetes.Kubeconfig = %q, want /tmp/from-env", cfg.Kubernetes.Kubeconfig)
	}
	if !cfg.Observability.Tracing.Enabled {
		t.Fatal("Observability.Tracing.Enabled = false, want true")
	}
	if cfg.Observability.Tracing.Endpoint != "http://otel-collector:4317" {
		t.Fatalf("Observability.Tracing.Endpoint = %q, want http://otel-collector:4317", cfg.Observability.Tracing.Endpoint)
	}
	if cfg.Observability.Tracing.ServiceName != "metal-provider-test" {
		t.Fatalf("Observability.Tracing.ServiceName = %q, want metal-provider-test", cfg.Observability.Tracing.ServiceName)
	}
	if cfg.Observability.Metrics.Port != 9200 {
		t.Fatalf("Observability.Metrics.Port = %d, want 9200", cfg.Observability.Metrics.Port)
	}

	cfg.Kubernetes.Kubeconfig = "/tmp/from-config"
	manager.SetConfig(cfg)
	manager.ApplyEnvironmentOverrides()

	if manager.Config().Kubernetes.Kubeconfig != "/tmp/from-config" {
		t.Fatalf("Kubernetes.Kubeconfig = %q, want /tmp/from-config", manager.Config().Kubernetes.Kubeconfig)
	}
}

func TestManagerStartReloadsOnWriteEvent(t *testing.T) {
	manager, path := newTestManager(t, "server:\n  port: 50051\n")
	defer manager.Stop()

	reloads := make(chan AppConfig, 4)
	manager.OnReload(func(cfg AppConfig) error {
		reloads <- cfg
		return nil
	})

	if err := manager.Start(); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	writeTestConfig(t, path, "server:\n  port: 52000\n")

	timeout := time.After(5 * time.Second)
	for {
		select {
		case cfg := <-reloads:
			if cfg.Server.Port == 52000 {
				return
			}
		case <-timeout:
			t.Fatal("timed out waiting for watcher reload")
		}
	}
}

func TestManagerStopIsIdempotent(t *testing.T) {
	manager, _ := newTestManager(t, "{}\n")

	manager.Stop()

	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("Stop() panicked on second call: %v", recovered)
		}
	}()

	manager.Stop()
}