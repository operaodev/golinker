package golinker

import (
	"slices"
	"strings"
)

// SecondaryServiceUUID is the alternate GATT service advertised by some
// compatible controllers.
const SecondaryServiceUUID = "00010203-0405-0607-0809-0a0b0c0d1912"

// ServiceUUIDs returns every GATT service UUID that identifies a compatible
// controller. The returned slice is a copy and may be retained.
func ServiceUUIDs() []string {
	return []string{ServiceUUID, SecondaryServiceUUID}
}

// IsCompatibleService reports whether serviceUUID belongs to a compatible
// controller. The comparison is case-insensitive.
func IsCompatibleService(serviceUUID string) bool {
	return strings.EqualFold(serviceUUID, ServiceUUID) ||
		strings.EqualFold(serviceUUID, SecondaryServiceUUID)
}

// IsCompatible reports whether any advertised service UUID identifies a
// compatible controller. It only inspects the advertisement data and performs
// no BLE connection or GATT discovery.
func IsCompatible(advertisedServiceUUIDs []string) bool {
	return slices.ContainsFunc(advertisedServiceUUIDs, IsCompatibleService)
}
