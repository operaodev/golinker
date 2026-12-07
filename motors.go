package golinker

import (
	"context"
	"fmt"
	"time"
)

const (
	codeMotorRead = 179  // motor read
	opMotorWrite  = 0x33 // motor write
)

// ReadMotorConfig reads the four motor levels and the off-time field
// (code 179). Intensities are the raw 0..255 values used by the firmware.
func (d *Device) ReadMotorConfig(ctx context.Context) (MotorConfig, error) {
	f, err := d.requestSimple(ctx, codeMotorRead, []byte{0}, true)
	if err != nil {
		return MotorConfig{}, err
	}
	return motorFromWire(f.Payload)
}

func validateMotorConfig(m MotorConfig) error {
	for name, v := range map[string]int{
		"left": m.Left, "right": m.Right, "left shock": m.LeftShock, "right shock": m.RightShock,
	} {
		if v < 0 || v > 255 {
			return fmt.Errorf("golinker: motor %s level must be 0..255, got %d", name, v)
		}
	}
	return nil
}

// WriteMotorConfig stores intensity settings (opcode 0x33). It does not
// activate the motors; use Rumble with a MotorActivation transport for that.
func (d *Device) WriteMotorConfig(ctx context.Context, m MotorConfig) error {
	if err := validateMotorConfig(m); err != nil {
		return err
	}
	_, err := d.requestPacked(ctx, opMotorWrite, m.wire(), 0, true)
	if err != nil {
		return fmt.Errorf("golinker: write motor config: %w", err)
	}
	return nil
}

// ShutdownAfter decodes the "no operation shutdown time" stored in the four
// off-time bytes. Each firmware unit is 5 ms.
func (m MotorConfig) ShutdownAfter() time.Duration {
	units := uint32(m.OffTimes[3])<<24 | uint32(m.OffTimes[2])<<16 | uint32(m.OffTimes[1])<<8 | uint32(m.OffTimes[0])
	return time.Duration(units) * 5 * time.Millisecond
}

// SetShutdownAfter writes the inactivity shutdown time.
func (m *MotorConfig) SetShutdownAfter(d time.Duration) error {
	if d < 0 {
		return fmt.Errorf("golinker: shutdown time cannot be negative")
	}
	units := uint64(d / (5 * time.Millisecond))
	if units > 0xffffffff {
		return fmt.Errorf("golinker: shutdown time too large")
	}
	m.OffTimes[0] = byte(units)
	m.OffTimes[1] = byte(units >> 8)
	m.OffTimes[2] = byte(units >> 16)
	m.OffTimes[3] = byte(units >> 24)
	return nil
}

// ShutdownInfinite reports the firmware's "infinite" marker.
func (m MotorConfig) ShutdownInfinite() bool {
	return m.OffTimes == [4]byte{0xff, 0xff, 0xff, 0xff}
}

// SetShutdownInfinite disables inactivity shutdown.
func (m *MotorConfig) SetShutdownInfinite() {
	m.OffTimes = [4]byte{0xff, 0xff, 0xff, 0xff}
}
