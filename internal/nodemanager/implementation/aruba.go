package implementation

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"time"
)

// ArubaClientOptions configures the ArubaClient.
type ArubaClientOptions struct {
	Timeout         time.Duration
	InsecureSkipTLS bool
}

// PoEController controls Power over Ethernet ports on network switches.
// This is a local copy of waker.PoEController to avoid import cycles.
type PoEController interface {
	SetPortPoE(ctx context.Context, port int, enabled bool) error
	GetPortPoE(ctx context.Context, port int) (bool, error)
	PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error
}

// arubaClient implements PoEController for HP/Aruba AOS-S switches.
// It uses the REST API documented in the Aruba REST API for AOS-S.
type arubaClient struct {
	baseURL   string
	client    *http.Client
	mu        sync.Mutex
	sessionID string
	loggedIn  bool
}

// loginRequest is the JSON body for login.
type loginRequest struct {
	UserName string `json:"userName"`
	Password string `json:"password"`
}

// loginResponse is the JSON response from login.
type loginResponse struct {
	Cookie string `json:"cookie"`
	Status string `json:"status"`
	URI    string `json:"uri"`
}

// poePortConfig represents the PoE configuration for a port.
type poePortConfig struct {
	PortID       string `json:"port_id"`
	IsPoEEnabled bool   `json:"is_poe_enabled"`
}

// poePortStatus represents the PoE status response from the API.
type poePortStatus struct {
	PortID       string `json:"port_id"`
	IsPoEEnabled bool   `json:"is_poe_enabled"`
}

// newArubaClient creates a new client for an Aruba switch.
func newArubaClient(baseURL string, opts ArubaClientOptions) (*arubaClient, error) {
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}

	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: opts.InsecureSkipTLS,
		},
	}

	return &arubaClient{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		client: &http.Client{
			Timeout:   opts.Timeout,
			Jar:       jar,
			Transport: transport,
		},
	}, nil
}

// Login authenticates with the switch and stores the session cookie.
func (c *arubaClient) Login(ctx context.Context, username, password string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.loggedIn {
		return nil
	}

	body, err := json.Marshal(loginRequest{
		UserName: username,
		Password: password,
	})
	if err != nil {
		return fmt.Errorf("marshal login request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/rest/v1/login-sessions", strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("login request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("login failed with status %d: %s", resp.StatusCode, string(respBody))
	}

	var loginResp loginResponse
	if err := json.NewDecoder(resp.Body).Decode(&loginResp); err != nil {
		return fmt.Errorf("decode login response: %w", err)
	}

	c.sessionID = loginResp.Cookie
	c.loggedIn = true
	return nil
}

// Logout ends the session with the switch.
func (c *arubaClient) Logout(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.loggedIn {
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		c.baseURL+"/rest/v1/login-sessions", nil)
	if err != nil {
		return fmt.Errorf("create logout request: %w", err)
	}
	req.Header.Set("Cookie", c.sessionID)

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("logout request failed: %w", err)
	}
	defer resp.Body.Close()

	c.loggedIn = false
	c.sessionID = ""
	return nil
}

// GetPortPoE returns the current PoE enabled state of a specific port.
func (c *arubaClient) GetPortPoE(ctx context.Context, port int) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.loggedIn {
		return false, fmt.Errorf("not logged in")
	}

	url := fmt.Sprintf("%s/rest/v1/ports/%d/poe", c.baseURL, port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, fmt.Errorf("create get poe request: %w", err)
	}
	req.Header.Set("Cookie", c.sessionID)

	resp, err := c.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("get poe request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return false, fmt.Errorf("get poe failed with status %d: %s", resp.StatusCode, string(respBody))
	}

	var status poePortStatus
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return false, fmt.Errorf("decode poe status response: %w", err)
	}

	return status.IsPoEEnabled, nil
}

// SetPortPoE enables or disables PoE on a specific port.
func (c *arubaClient) SetPortPoE(ctx context.Context, port int, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.loggedIn {
		return fmt.Errorf("not logged in")
	}

	body, err := json.Marshal(poePortConfig{
		PortID:       fmt.Sprintf("%d", port),
		IsPoEEnabled: enabled,
	})
	if err != nil {
		return fmt.Errorf("marshal poe config: %w", err)
	}

	url := fmt.Sprintf("%s/rest/v1/ports/%d/poe", c.baseURL, port)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create poe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", c.sessionID)

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("poe request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("set poe failed with status %d: %s", resp.StatusCode, string(respBody))
	}

	return nil
}

// PowerCyclePort disables PoE, waits, then re-enables it.
func (c *arubaClient) PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error {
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

// AuthenticatedArubaClient wraps arubaClient with automatic login/logout.
type AuthenticatedArubaClient struct {
	client   *arubaClient
	username string
	password string
}

// Ensure AuthenticatedArubaClient implements PoEController
var _ PoEController = (*AuthenticatedArubaClient)(nil)

// NewAuthenticatedArubaClient creates an auto-authenticating PoE controller.
// This is the factory function for creating Aruba PoE controllers.
func NewAuthenticatedArubaClient(baseURL, username, password string, opts ArubaClientOptions) (*AuthenticatedArubaClient, error) {
	client, err := newArubaClient(baseURL, opts)
	if err != nil {
		return nil, err
	}
	return &AuthenticatedArubaClient{
		client:   client,
		username: username,
		password: password,
	}, nil
}

// SetPortPoE implements PoEController with automatic authentication.
func (a *AuthenticatedArubaClient) SetPortPoE(ctx context.Context, port int, enabled bool) error {
	if err := a.client.Login(ctx, a.username, a.password); err != nil {
		return err
	}
	defer func() { _ = a.client.Logout(context.Background()) }()
	return a.client.SetPortPoE(ctx, port, enabled)
}

// GetPortPoE implements PoEController with automatic authentication.
func (a *AuthenticatedArubaClient) GetPortPoE(ctx context.Context, port int) (bool, error) {
	if err := a.client.Login(ctx, a.username, a.password); err != nil {
		return false, err
	}
	defer func() { _ = a.client.Logout(context.Background()) }()
	return a.client.GetPortPoE(ctx, port)
}

// PowerCyclePort implements PoEController with automatic authentication.
func (a *AuthenticatedArubaClient) PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error {
	if err := a.client.Login(ctx, a.username, a.password); err != nil {
		return err
	}
	defer func() { _ = a.client.Logout(context.Background()) }()
	return a.client.PowerCyclePort(ctx, port, offDuration)
}
