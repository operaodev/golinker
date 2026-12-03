//go:build !windows

package xinput

import (
	"errors"
	"time"
)

type State struct {
	Buttons      uint16
	LeftTrigger  float64
	RightTrigger float64
	LeftX        float64
	LeftY        float64
	RightX       float64
	RightY       float64
}

type Device struct{ Index int }

func Open() (*Device, error) { return nil, errors.New("xinput: Windows only") }
func (d *Device) SetVibration(_, _ float64) error {
	return errors.New("xinput: Windows only")
}
func (d *Device) Rumble(_, _ float64, _ time.Duration) error {
	return errors.New("xinput: Windows only")
}
func (d *Device) State() (State, error) { return State{}, errors.New("xinput: Windows only") }
func (d *Device) Buttons() (uint16, error) {
	return 0, errors.New("xinput: Windows only")
}
