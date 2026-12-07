package golinker

import "testing"

func TestIsCompatibleService(t *testing.T) {
	for _, uuid := range []string{ServiceUUID, SecondaryServiceUUID, "D7F010E0-660D-46E9-96C3-19C4148BDAB5"} {
		if !IsCompatibleService(uuid) {
			t.Fatalf("IsCompatibleService(%q) = false, want true", uuid)
		}
	}
	for _, uuid := range []string{"", "0000180f-0000-1000-8000-00805f9b34fb", "d7f010e1-660d-46e9-96c3-19c4148bdab5"} {
		if IsCompatibleService(uuid) {
			t.Fatalf("IsCompatibleService(%q) = true, want false", uuid)
		}
	}
}

func TestIsCompatible(t *testing.T) {
	if !IsCompatible([]string{"0000180f-0000-1000-8000-00805f9b34fb", ServiceUUID}) {
		t.Fatal("IsCompatible() = false with a compatible service")
	}
	if IsCompatible([]string{"0000180f-0000-1000-8000-00805f9b34fb"}) {
		t.Fatal("IsCompatible() = true without a compatible service")
	}
	if IsCompatible(nil) {
		t.Fatal("IsCompatible(nil) = true")
	}
}
