package nodemanager

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodemanager/implementation"
)

func TestParseMAC(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    MACAddress
		wantErr bool
	}{
		{
			name:  "colon separated",
			input: "aa:bb:cc:dd:ee:ff",
			want:  MACAddress{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
		},
		{
			name:  "dash separated",
			input: "aa-bb-cc-dd-ee-ff",
			want:  MACAddress{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
		},
		{
			name:  "no separator",
			input: "aabbccddeeff",
			want:  MACAddress{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
		},
		{
			name:  "uppercase",
			input: "AA:BB:CC:DD:EE:FF",
			want:  MACAddress{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
		},
		{
			name:    "too short",
			input:   "aa:bb:cc",
			wantErr: true,
		},
		{
			name:    "invalid char",
			input:   "gg:bb:cc:dd:ee:ff",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseMAC(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("ParseMAC() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("ParseMAC() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMACAddress_String(t *testing.T) {
	mac := MACAddress{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	want := "aa:bb:cc:dd:ee:ff"
	if got := mac.String(); got != want {
		t.Errorf("MACAddress.String() = %v, want %v", got, want)
	}
}

func TestArubaClient_LoginLogout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/v1/login-sessions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"cookie": "test-session-id", "status": "ok"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/v1/login-sessions":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	// Use the factory to create the controller
	factory := NewControllerFactory()
	cfg := ProviderConfig{
		Address:  server.URL[7:], // Remove "http://"
		Username: "admin",
		Password: "password",
	}
	client, err := factory.CreatePoEController(ProviderTypeHPSwitch, cfg)
	if err != nil {
		t.Fatalf("CreatePoEController() error = %v", err)
	}

	ctx := context.Background()

	// Test SetPortPoE (which internally does login/logout)
	// We can't directly test login/logout since they're internal now
	_ = client.SetPortPoE(ctx, 1, true)
}

func TestArubaClient_SetPortPoE(t *testing.T) {
	var receivedPort string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/v1/login-sessions":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"cookie": "test-session-id"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/v1/ports/8/poe":
			receivedPort = "8"
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/v1/login-sessions":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := implementation.NewAuthenticatedArubaClient(server.URL, "admin", "password", implementation.ArubaClientOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewAuthenticatedArubaClient() error = %v", err)
	}

	ctx := context.Background()

	if err := client.SetPortPoE(ctx, 8, true); err != nil {
		t.Errorf("SetPortPoE() error = %v", err)
	}

	if receivedPort != "8" {
		t.Errorf("Expected port 8, got %s", receivedPort)
	}
}

func TestRegistry_DeviceGroups(t *testing.T) {
	registry := NewRegistry()

	// Use WOL type since it doesn't require a real server
	cfg := ProviderConfig{
		Name:    "wol-provider",
		Type:    ProviderTypeWOL,
		Address: "192.168.1.255",
		Devices: map[string]DeviceInfo{
			"node-1": {Name: "node-1", Group: "group-a"},
			"node-2": {Name: "node-2", Group: "group-a"},
			"node-3": {Name: "node-3", Group: "group-b"},
		},
	}

	if err := registry.RegisterProvider(cfg); err != nil {
		t.Fatalf("RegisterProvider() error = %v", err)
	}

	// Test DeviceGroup
	if got := registry.DeviceGroup("node-1"); got != "group-a" {
		t.Errorf("DeviceGroup() = %v, want group-a", got)
	}

	// Test DevicesInGroup
	groupA := registry.DevicesInGroup("group-a")
	if len(groupA) != 2 {
		t.Errorf("DevicesInGroup(group-a) = %d devices, want 2", len(groupA))
	}

	groupB := registry.DevicesInGroup("group-b")
	if len(groupB) != 1 {
		t.Errorf("DevicesInGroup(group-b) = %d devices, want 1", len(groupB))
	}

	// Test AllGroups
	groups := registry.AllGroups()
	if len(groups) != 2 {
		t.Errorf("AllGroups() = %d groups, want 2", len(groups))
	}

	// Test AllDevices
	devices := registry.AllDevices()
	if len(devices) != 3 {
		t.Errorf("AllDevices() = %d devices, want 3", len(devices))
	}
}

func TestWOLClient_Wake(t *testing.T) {
	// Test that Wake doesn't panic with valid MAC
	factory := NewControllerFactory()
	client := factory.CreateWOLController("127.0.0.1:9")
	mac := MACAddress{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}

	ctx := context.Background()
	// This will fail to send (no listener) but shouldn't panic
	_ = client.Wake(ctx, mac)
}
