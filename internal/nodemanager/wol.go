package nodemanager

import (
	"fmt"
	"strings"
)

// ParseMAC parses a MAC address string into MACAddress.
// Accepts formats: "aa:bb:cc:dd:ee:ff", "aa-bb-cc-dd-ee-ff", "aabbccddeeff".
func ParseMAC(s string) (MACAddress, error) {
	var mac MACAddress

	// Remove common separators
	s = strings.ReplaceAll(s, ":", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ToLower(s)

	if len(s) != 12 {
		return mac, fmt.Errorf("invalid MAC address length: %s", s)
	}

	for i := 0; i < 6; i++ {
		b, err := parseHexByte(s[i*2 : i*2+2])
		if err != nil {
			return mac, fmt.Errorf("invalid MAC address: %w", err)
		}
		mac[i] = b
	}

	return mac, nil
}

func parseHexByte(s string) (byte, error) {
	if len(s) != 2 {
		return 0, fmt.Errorf("invalid hex byte: %s", s)
	}

	var result byte
	for i := 0; i < 2; i++ {
		result <<= 4
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			result |= c - '0'
		case c >= 'a' && c <= 'f':
			result |= c - 'a' + 10
		case c >= 'A' && c <= 'F':
			result |= c - 'A' + 10
		default:
			return 0, fmt.Errorf("invalid hex character: %c", c)
		}
	}
	return result, nil
}
