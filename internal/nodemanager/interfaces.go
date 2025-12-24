// Package nodemanager provides power control interfaces and implementations
// for managing physical nodes via PoE switches or Wake-on-LAN.
package nodemanager

import (
	"context"
	"time"
)

// PowerController is the main interface for controlling device power.
// It abstracts the underlying mechanism (PoE, WOL, etc.).
type PowerController interface {
	// PowerOn turns on the device.
	PowerOn(ctx context.Context, deviceName string) error
	// PowerOff turns off the device (not applicable to WOL).
	PowerOff(ctx context.Context, deviceName string) error
}

// PoEController controls Power over Ethernet ports on network switches.
type PoEController interface {
	// SetPortPoE enables or disables PoE on a specific port.
	SetPortPoE(ctx context.Context, port int, enabled bool) error
	// GetPortPoE returns the current PoE enabled state of a specific port.
	GetPortPoE(ctx context.Context, port int) (bool, error)
	// PowerCyclePort disables PoE briefly then re-enables it.
	PowerCyclePort(ctx context.Context, port int, offDuration time.Duration) error
}

// WOLController sends Wake-on-LAN magic packets.
type WOLController interface {
	// Wake sends a magic packet to wake the device with the given MAC.
	Wake(ctx context.Context, mac MACAddress) error
}

// MACAddress represents a hardware MAC address.
type MACAddress [6]byte

// String returns the MAC address in standard colon-separated format.
func (m MACAddress) String() string {
	return formatMAC(m[:])
}

func formatMAC(b []byte) string {
	if len(b) != 6 {
		return ""
	}
	return sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

func sprintf(format string, a ...interface{}) string {
	return sprintfImpl(format, a...)
}

func sprintfImpl(format string, args ...interface{}) string {
	result := make([]byte, 0, 17)
	argIdx := 0
	for i := 0; i < len(format); i++ {
		if format[i] == '%' && i+3 <= len(format) && format[i+1:i+4] == "02x" {
			if argIdx < len(args) {
				b := args[argIdx].(byte)
				result = appendHex(result, b)
				argIdx++
			}
			i += 3
		} else {
			result = append(result, format[i])
		}
	}
	return string(result)
}

func appendHex(dst []byte, b byte) []byte {
	const hex = "0123456789abcdef"
	return append(dst, hex[b>>4], hex[b&0x0f])
}
