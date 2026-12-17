package golinker

import (
	"errors"
	"slices"
	"strings"
)

const (
	// ServiceUUID is the primary configuration GATT service.
	ServiceUUID = "d7f010e0-660d-46e9-96c3-19c4148bdab5"
	// WriteCharUUID receives encrypted protocol frames.
	WriteCharUUID = "d7f010e1-660d-46e9-96c3-19c4148bdab5"
	// NotifyCharUUID delivers encrypted responses.
	NotifyCharUUID = "d7f010e2-660d-46e9-96c3-19c4148bdab5"

	// SecondaryServiceUUID is the alternate configuration service advertised
	// by some compatible controllers.
	SecondaryServiceUUID = "00010203-0405-0607-0809-0a0b0c0d1912"
)

// ErrIncompatible is returned when the transport does not advertise a
// compatible configuration service.
var ErrIncompatible = errors.New("golinker: controller does not advertise a compatible service")

// IsCompatibleService reports whether serviceUUID is one of the configuration
// services supported by this protocol. Comparison is case-insensitive.
func IsCompatibleService(serviceUUID string) bool {
	return strings.EqualFold(serviceUUID, ServiceUUID) ||
		strings.EqualFold(serviceUUID, SecondaryServiceUUID)
}

// IsCompatible reports whether any of the advertised service UUIDs identifies
// a compatible controller.
func IsCompatible(serviceUUIDs []string) bool {
	return slices.ContainsFunc(serviceUUIDs, IsCompatibleService)
}
