package app

import (
	"context"
	"testing"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/config"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodemanager"
	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/store"
)

func TestLoader_ArubaTypeAlias(t *testing.T) {
	// "aruba" in config should be accepted and mapped to hp-switch so provider registers successfully
	registry := nodemanager.NewRegistry()
	power := &mockPowerAPIForLoader{}
	nodeStore := store.NewNodeStore(power)
	loader := NewLoader(registry, nodeStore, nil)

	cfg := config.AppConfig{
		NodeGroups: map[string]config.NodeGroupConfig{},
		Providers: []config.ProviderConfig{
			{
				Name: "switch-01",
				IP:   "192.168.1.2",
				Type: "aruba", // README example uses this; loader should map to hp-switch
				Credentials: config.CredentialsConfig{
					Username: "admin",
					Password: "secret",
				},
				Devices: map[string]config.DeviceConfig{
					"1": {Name: "node-1", Group: "metal-pool-1"},
				},
			},
		},
	}

	err := loader.Load(cfg)
	if err != nil {
		t.Fatalf("Load with type aruba failed: %v", err)
	}

	if !registry.HasProvider("switch-01") {
		t.Error("provider switch-01 was not registered")
	}
	devices := registry.DevicesInGroup("metal-pool-1")
	if len(devices) != 1 || devices[0] != "node-1" {
		t.Errorf("DevicesInGroup(metal-pool-1) = %v, want [node-1]", devices)
	}
}

// mockPowerAPIForLoader implements server.PowerAPI for loader tests (store needs it).
type mockPowerAPIForLoader struct{}

func (m *mockPowerAPIForLoader) PowerOn(context.Context, string) error { return nil }
func (m *mockPowerAPIForLoader) PowerOff(context.Context, string) error   { return nil }
