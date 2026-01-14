package implementation

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/paultyng/go-unifi/unifi"
)

// UnifiClientOptions configures the UnifiClient.
type UnifiClientOptions struct {
	Timeout         time.Duration
	InsecureSkipTLS bool
}

// unifiClient implements PoEController for Unifi switches.
// It uses the go-unifi library to interact with the Unifi Controller API.
type unifiClient struct {
	client     *unifi.Client
	mu         sync.Mutex
	loggedIn   bool
	site       string // Unifi site (usually "default")
	deviceMAC  string // MAC address of the target switch device
	deviceName string // Name of the target switch device (optional)
}

// newUnifiClient creates a new client for a Unifi switch.
func newUnifiClient(baseURL string, opts UnifiClientOptions, deviceMAC, deviceName string) (*unifiClient, error) {
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}

	client := &unifi.Client{}

	// Set the base URL for the Unifi controller
	if err := client.SetBaseURL(baseURL); err != nil {
		return nil, fmt.Errorf("set base URL: %w", err)
	}

	return &unifiClient{
		client:     client,
		site:       "default", // Default site name for Unifi
		deviceMAC:  deviceMAC,
		deviceName: deviceName,
	}, nil
}

// Login authenticates with the Unifi controller.
func (c *unifiClient) Login(ctx context.Context, username, password string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.loggedIn {
		return nil
	}

	if err := c.client.Login(ctx, username, password); err != nil {
		return fmt.Errorf("unifi login failed: %w", err)
	}

	c.loggedIn = true
	return nil
}

// Logout ends the session with the Unifi controller.
func (c *unifiClient) Logout(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.loggedIn {
		return nil
	}

	// Note: The go-unifi client doesn't have a Logout method
	// Sessions expire automatically
	c.loggedIn = false
	return nil
}

// getDevice retrieves the target device from the Unifi controller.
func (c *unifiClient) getDevice(ctx context.Context) (*unifi.Device, error) {
	if !c.loggedIn {
		return nil, fmt.Errorf("not logged in")
	}

	// If we have a device MAC, try to get it directly
	if c.deviceMAC != "" {
		device, err := c.client.GetDeviceByMAC(ctx, c.site, c.deviceMAC)
		if err == nil {
			return device, nil
		}
	}

	// Otherwise, list all devices and find the first switch
	devices, err := c.client.ListDevice(ctx, c.site)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}

	for i := range devices {
		if devices[i].Type == "usw" { // Unifi Switch
			// If deviceName is specified, match by name
			if c.deviceName != "" && devices[i].Name != c.deviceName {
				continue
			}
			return &devices[i], nil
		}
	}

	return nil, fmt.Errorf("no unifi switch found")
}

// GetPortPoE returns the current PoE enabled state of a specific port.
func (c *unifiClient) GetPortPoE(ctx context.Context, port int) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	device, err := c.getDevice(ctx)
	if err != nil {
		return false, err
	}

	// Check port overrides first
	for _, override := range device.PortOverrides {
		if override.PortIDX == port {
			return override.PoeMode != "off" && override.PoeMode != "", nil
		}
	}

	// If no override, assume default behavior (auto PoE)
	// In Unifi switches, the default is typically "auto" unless explicitly set to "off"
	return true, nil
}

// SetPortPoE enables or disables PoE on a specific port.
func (c *unifiClient) SetPortPoE(ctx context.Context, port int, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	device, err := c.getDevice(ctx)
	if err != nil {
		return err
	}

	// Determine the PoE mode to set
	poeMode := "off"
	if enabled {
		poeMode = "auto"
	}

	// Get current port overrides
	portOverrides := device.PortOverrides
	if portOverrides == nil {
		portOverrides = []unifi.DevicePortOverrides{}
	}

	// Find or create port override
	found := false
	for i := range portOverrides {
		if portOverrides[i].PortIDX == port {
			portOverrides[i].PoeMode = poeMode
			found = true
			break
		}
	}

	if !found {
		portOverrides = append(portOverrides, unifi.DevicePortOverrides{
			PortIDX: port,
			PoeMode: poeMode,
		})
	}

	// Update device with new port configuration
	deviceUpdate := &unifi.Device{
		ID:            device.ID,
		MAC:           device.MAC,
		PortOverrides: portOverrides,
	}

	if _, err := c.client.UpdateDevice(ctx, c.site, deviceUpdate); err != nil {
		return fmt.Errorf("update device port config: %w", err)
	}

	return nil
}

// PowerCyclePort disables PoE, waits, then re-enables it.
func (c *unifiClient) PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error {
	if err := c.SetPortPoE(ctx, port, false); err != nil {
		return fmt.Errorf("disable poe: %w", err)
	}

	select {
	case <-time.After(offDuration):
	case <-ctx.Done():
		return ctx.Err()
	}

	if err := c.SetPortPoE(ctx, port, true); err != nil {
		return fmt.Errorf("enable poe: %w", err)
	}

	return nil
}

// AuthenticatedUnifiClient wraps unifiClient with automatic login/logout.
type AuthenticatedUnifiClient struct {
	client   *unifiClient
	username string
	password string
}

// Ensure AuthenticatedUnifiClient implements PoEController
var _ PoEController = (*AuthenticatedUnifiClient)(nil)

// NewAuthenticatedUnifiClient creates an auto-authenticating PoE controller.
// This is the factory function for creating Unifi PoE controllers.
// deviceMAC and deviceName are optional and can be used to target a specific switch.
func NewAuthenticatedUnifiClient(baseURL, username, password string, opts UnifiClientOptions) (*AuthenticatedUnifiClient, error) {
	// For now, we'll use empty deviceMAC and deviceName
	// In a production setup, these could be passed in the config
	client, err := newUnifiClient(baseURL, opts, "", "")
	if err != nil {
		return nil, err
	}
	return &AuthenticatedUnifiClient{
		client:   client,
		username: username,
		password: password,
	}, nil
}

// SetPortPoE implements PoEController with automatic authentication.
func (a *AuthenticatedUnifiClient) SetPortPoE(ctx context.Context, port int, enabled bool) error {
	if err := a.client.Login(ctx, a.username, a.password); err != nil {
		return err
	}
	defer func() { _ = a.client.Logout(context.Background()) }()
	return a.client.SetPortPoE(ctx, port, enabled)
}

// GetPortPoE implements PoEController with automatic authentication.
func (a *AuthenticatedUnifiClient) GetPortPoE(ctx context.Context, port int) (bool, error) {
	if err := a.client.Login(ctx, a.username, a.password); err != nil {
		return false, err
	}
	defer func() { _ = a.client.Logout(context.Background()) }()
	return a.client.GetPortPoE(ctx, port)
}

// PowerCyclePort implements PoEController with automatic authentication.
func (a *AuthenticatedUnifiClient) PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error {
	if err := a.client.Login(ctx, a.username, a.password); err != nil {
		return err
	}
	defer func() { _ = a.client.Logout(context.Background()) }()
	return a.client.PowerCyclePort(ctx, port, offDuration)
}
