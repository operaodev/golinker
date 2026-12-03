//go:build !windows

package hidpro

import (
	"errors"
	"time"
)

// Report is one HID input report.
type Report struct {
	Time time.Time
	Data []byte
}

// Device is unavailable outside Windows.
type Device struct {
	Path      string
	VendorID  uint16
	ProductID uint16
	InputLen  int
	OutputLen int
}

func Open(_, _ uint16) (*Device, error) {
	return nil, errors.New("hidpro: Windows only")
}

func OpenGamepad() (*Device, error) {
	return nil, errors.New("hidpro: Windows only")
}

func (d *Device) Reports() <-chan Report { return nil }
func (d *Device) Write([]byte) error     { return errors.New("hidpro: Windows only") }
func (d *Device) Close() error           { return nil }
func (d *Device) EnableIMUAndRumble() error {
	return errors.New("hidpro: Windows only")
}
func (d *Device) Rumble(_, _ float64, _ time.Duration) error {
	return errors.New("hidpro: Windows only")
}
