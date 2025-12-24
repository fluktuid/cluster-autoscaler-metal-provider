package implementation

import (
	"context"
	"fmt"
	"net"
	"strings"
)

const (
	// WOLPort is the standard port for Wake-on-LAN magic packets.
	WOLPort = 9
	// MagicPacketSize is 6 bytes of 0xFF + 16 repetitions of MAC (6 bytes each).
	MagicPacketSize = 6 + 16*6 // 102 bytes
)

// MACAddress represents a 6-byte MAC address.
type MACAddress [6]byte

// ParseMAC parses a MAC address string into a MACAddress.
func ParseMAC(mac string) (MACAddress, error) {
	hw, err := net.ParseMAC(mac)
	if err != nil {
		return MACAddress{}, fmt.Errorf("parse MAC address: %w", err)
	}
	if len(hw) != 6 {
		return MACAddress{}, fmt.Errorf("invalid MAC address length: %d", len(hw))
	}
	var addr MACAddress
	copy(addr[:], hw)
	return addr, nil
}

// WOLController sends Wake-on-LAN magic packets.
// This is a local copy of waker.WOLController to avoid import cycles.
type WOLController interface {
	Wake(ctx context.Context, mac MACAddress) error
}

// wolClient implements WOLController for sending Wake-on-LAN magic packets.
type wolClient struct {
	broadcastAddr string
}

// Ensure wolClient implements WOLController
var _ WOLController = (*wolClient)(nil)

// NewWOLClient creates a new WOL client that broadcasts to the given address.
// broadcastAddr should be like "192.168.1.255:9" or just "192.168.1.255".
// This is the factory function for creating WOL controllers.
func NewWOLClient(broadcastAddr string) *wolClient {
	if !strings.Contains(broadcastAddr, ":") {
		broadcastAddr = fmt.Sprintf("%s:%d", broadcastAddr, WOLPort)
	}
	return &wolClient{
		broadcastAddr: broadcastAddr,
	}
}

// Wake sends a magic packet to wake the device with the given MAC address.
func (w *wolClient) Wake(ctx context.Context, mac MACAddress) error {
	// Build magic packet: 6 bytes of 0xFF followed by MAC repeated 16 times
	packet := make([]byte, MagicPacketSize)

	// First 6 bytes are 0xFF
	for i := 0; i < 6; i++ {
		packet[i] = 0xFF
	}

	// Repeat MAC address 16 times
	for i := 0; i < 16; i++ {
		copy(packet[6+i*6:], mac[:])
	}

	// Send via UDP broadcast
	conn, err := net.Dial("udp", w.broadcastAddr)
	if err != nil {
		return fmt.Errorf("dial broadcast: %w", err)
	}
	defer conn.Close()

	if _, err := conn.Write(packet); err != nil {
		return fmt.Errorf("send magic packet: %w", err)
	}

	return nil
}
