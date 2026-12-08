package golinker

import "strings"

// SecondaryServiceUUID is the alternate GATT service advertised by some
// compatible controllers.
const SecondaryServiceUUID = "00010203-0405-0607-0809-0a0b0c0d1912"

// IsCompatibleService reports whether serviceUUID belongs to a compatible
// controller. The comparison is case-insensitive.
func IsCompatibleService(serviceUUID string) bool {
	return strings.EqualFold(serviceUUID, ServiceUUID) ||
		strings.EqualFold(serviceUUID, SecondaryServiceUUID)
}
