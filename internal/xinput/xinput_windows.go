//go:build windows

// Package xinput provides the small subset of XInput needed by the hardware
// test: device discovery, button state and vibration.
package xinput

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	dll      = syscall.NewLazyDLL("xinput1_4.dll")
	getState = dll.NewProc("XInputGetState")
	setState = dll.NewProc("XInputSetState")
)

type gamepad struct {
	Buttons      uint16
	LeftTrigger  byte
	RightTrigger byte
	ThumbLX      int16
	ThumbLY      int16
	ThumbRX      int16
	ThumbRY      int16
}

type state struct {
	PacketNumber uint32
	Gamepad      gamepad
}

type vibration struct {
	Left  uint16
	Right uint16
}

// State is a normalized XInput sample.
type State struct {
	Buttons      uint16
	LeftTrigger  float64
	RightTrigger float64
	LeftX        float64
	LeftY        float64
	RightX       float64
	RightY       float64
}

// Device is one connected XInput controller.
type Device struct {
	Index int
	mu    sync.Mutex
}

// Open finds the first connected XInput slot (0..3).
func Open() (*Device, error) {
	for i := range 4 {
		var s state
		r, _, _ := getState.Call(uintptr(i), uintptr(unsafe.Pointer(&s)))
		if r == 0 {
			return &Device{Index: i}, nil
		}
	}
	return nil, errors.New("xinput: no connected controller")
}

// SetVibration sets left/right motor speeds in the 0..1 range.
func (d *Device) SetVibration(left, right float64) error {
	if left < 0 {
		left = 0
	} else if left > 1 {
		left = 1
	}
	if right < 0 {
		right = 0
	} else if right > 1 {
		right = 1
	}
	v := vibration{Left: uint16(left * 65535), Right: uint16(right * 65535)}
	d.mu.Lock()
	defer d.mu.Unlock()
	r, _, _ := setState.Call(uintptr(d.Index), uintptr(unsafe.Pointer(&v)))
	if r != 0 {
		return fmt.Errorf("xinput: XInputSetState failed with code %d", r)
	}
	return nil
}

// Rumble pulses both motors and always sends a stop command afterwards.
func (d *Device) Rumble(left, right float64, duration time.Duration) error {
	if err := d.SetVibration(left, right); err != nil {
		return err
	}
	time.Sleep(duration)
	return d.SetVibration(0, 0)
}

// State returns one normalized input sample.
func (d *Device) State() (State, error) {
	var s state
	r, _, _ := getState.Call(uintptr(d.Index), uintptr(unsafe.Pointer(&s)))
	if r != 0 {
		return State{}, fmt.Errorf("xinput: XInputGetState failed with code %d", r)
	}
	g := s.Gamepad
	axis := func(v int16) float64 {
		if v < 0 {
			return float64(v) / 32768
		}
		return float64(v) / 32767
	}
	trigger := func(v byte) float64 {
		if v == 0 {
			return 0
		}
		return float64(v) / 255
	}
	return State{
		Buttons: g.Buttons, LeftTrigger: trigger(g.LeftTrigger), RightTrigger: trigger(g.RightTrigger),
		LeftX: axis(g.ThumbLX), LeftY: axis(g.ThumbLY), RightX: axis(g.ThumbRX), RightY: axis(g.ThumbRY),
	}, nil
}

// Buttons returns the current XInput button bitmask.
func (d *Device) Buttons() (uint16, error) {
	s, err := d.State()
	return s.Buttons, err
}
