package nodemanager

import (
	"context"
	"fmt"
	"time"

	"github.com/tuxig/cluster-autoscaler-metal-provider/internal/nodemanager/implementation"
)

// PoEControllerFactory creates PoE controllers based on provider type.
type PoEControllerFactory interface {
	// CreatePoEController creates a new PoE controller for the given provider type.
	CreatePoEController(providerType ProviderType, config ProviderConfig) (PoEController, error)
}

// WOLControllerFactory creates WOL controllers.
type WOLControllerFactory interface {
	// CreateWOLController creates a new WOL controller.
	CreateWOLController(broadcastAddr string) WOLController
}

// ControllerFactory combines PoE and WOL controller factories.
type ControllerFactory interface {
	PoEControllerFactory
	WOLControllerFactory
}

// DefaultControllerFactory is the default implementation of ControllerFactory.
type DefaultControllerFactory struct{}

// NewControllerFactory creates a new default controller factory.
func NewControllerFactory() ControllerFactory {
	return &DefaultControllerFactory{}
}

// CreatePoEController creates a PoE controller based on provider type.
func (f *DefaultControllerFactory) CreatePoEController(providerType ProviderType, config ProviderConfig) (PoEController, error) {
	switch providerType {
	case ProviderTypeHPSwitch:
		impl, err := implementation.NewAuthenticatedArubaClient(
			fmt.Sprintf("http://%s", config.Address),
			config.Username,
			config.Password,
			implementation.ArubaClientOptions{
				Timeout:         10 * time.Second,
				InsecureSkipTLS: true,
			},
		)
		if err != nil {
			return nil, err
		}
		return &poeControllerAdapter{impl: impl}, nil
	case ProviderTypeUnifiSwitch:
		impl, err := implementation.NewAuthenticatedUnifiClient(
			fmt.Sprintf("https://%s", config.Address),
			config.Username,
			config.Password,
			implementation.UnifiClientOptions{
				Timeout:         10 * time.Second,
				InsecureSkipTLS: true,
			},
		)
		if err != nil {
			return nil, err
		}
		return &poeControllerAdapter{impl: impl}, nil
	default:
		return nil, fmt.Errorf("unsupported PoE provider type: %s", providerType)
	}
}

// CreateWOLController creates a WOL controller.
func (f *DefaultControllerFactory) CreateWOLController(broadcastAddr string) WOLController {
	impl := implementation.NewWOLClient(broadcastAddr)
	return &wolControllerAdapter{impl: impl}
}

// poeControllerAdapter wraps implementation.PoEController to implement waker.PoEController.
type poeControllerAdapter struct {
	impl implementation.PoEController
}

func (a *poeControllerAdapter) SetPortPoE(ctx context.Context, port int, enabled bool) error {
	return a.impl.SetPortPoE(ctx, port, enabled)
}

func (a *poeControllerAdapter) GetPortPoE(ctx context.Context, port int) (bool, error) {
	return a.impl.GetPortPoE(ctx, port)
}

func (a *poeControllerAdapter) PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error {
	return a.impl.PowerCyclePort(ctx, port, offDuration)
}

// wolControllerAdapter wraps implementation.WOLController to implement waker.WOLController.
type wolControllerAdapter struct {
	impl implementation.WOLController
}

func (a *wolControllerAdapter) Wake(ctx context.Context, mac MACAddress) error {
	// Convert waker.MACAddress to implementation.MACAddress
	implMAC := implementation.MACAddress(mac)
	return a.impl.Wake(ctx, implMAC)
}
