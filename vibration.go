package golinker

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"time"
)

const (
	VibrationMin float64 = 0.0
	VibrationMax float64 = 1.0
)

const (
	VibrationWeak    float64 = 0.25
	VibrationMedium  float64 = 0.5
	VibrationStrong  float64 = 0.75
	VibrationMaximum float64 = 1.0
	VibrationDefault float64 = 0.5
)

type Motor struct {
	Percent float64
}

type Vibration struct {
	Motors           []Motor
	ShutdownAfter    time.Duration
	ShutdownInfinite bool
}

func (v Vibration) clone() Vibration {
	return Vibration{
		Motors:           append([]Motor(nil), v.Motors...),
		ShutdownAfter:    v.ShutdownAfter,
		ShutdownInfinite: v.ShutdownInfinite,
	}
}

const (
	codeMotorRead = 0xb3
	opMotorWrite  = 0x33
	motorRawLen   = 9
	shutdownUnit  = 5 * time.Millisecond
)

func encodeMotorPercent(percent float64) uint8 {
	return uint8(math.Round(percent * 255))
}

func decodeMotorPercent(raw byte) float64 {
	return float64(raw) / 255
}

// motorSlotsFromCapabilities returns the active motor wire positions.
func motorSlotsFromCapabilities(caps *Capabilities) []int {
	if caps == nil {
		return nil
	}
	slots := make([]int, 0, len(caps.Motors))
	for i, on := range caps.Motors {
		if on {
			slots = append(slots, i)
		}
	}
	return slots
}

func (d *Device) readVibration(ctx context.Context, slots []int) (Vibration, [motorRawLen]byte, error) {
	f, err := d.requestSimple(ctx, codeMotorRead, []byte{0}, true)
	if err != nil {
		return Vibration{}, [motorRawLen]byte{}, fmt.Errorf("motor read: %w", err)
	}
	if len(f.Payload) < motorRawLen {
		return Vibration{}, [motorRawLen]byte{}, fmt.Errorf("golinker: motor payload too short: got %d bytes, want >= %d", len(f.Payload), motorRawLen)
	}
	var raw [motorRawLen]byte
	copy(raw[:], f.Payload[:motorRawLen])
	units := binary.LittleEndian.Uint32(raw[5:9])
	v := Vibration{
		Motors:           make([]Motor, len(slots)),
		ShutdownInfinite: units == 0xffffffff,
	}
	if !v.ShutdownInfinite {
		v.ShutdownAfter = time.Duration(units) * shutdownUnit
	}
	for i, slot := range slots {
		v.Motors[i] = Motor{Percent: decodeMotorPercent(raw[1+slot])}
	}
	return v, raw, nil
}

// ReadVibration returns a copy of the motor percentages loaded by Open.
func (d *Device) ReadVibration(ctx context.Context) (Vibration, error) {
	var out Vibration
	err := d.submit(ctx, func() error {
		out = d.vibration.clone()
		return nil
	})
	return out, err
}

func validateVibration(v Vibration, slots []int) error {
	if len(slots) == 0 {
		return fmt.Errorf("golinker: controller does not expose vibration motors")
	}
	if len(v.Motors) != len(slots) {
		return fmt.Errorf("golinker: vibration has %d motors, device supports %d", len(v.Motors), len(slots))
	}
	return nil
}

func clampPercent(percent float64) float64 {
	if math.IsNaN(percent) || percent < VibrationMin {
		return VibrationMin
	}
	if percent > VibrationMax {
		return VibrationMax
	}
	return percent
}

func normalizeVibration(v Vibration) Vibration {
	for i := range v.Motors {
		v.Motors[i].Percent = clampPercent(v.Motors[i].Percent)
	}
	return v
}

// writeVibration encodes motor percentages into the cached raw payload and
// writes it to the controller. Must run from the worker.
func (d *Device) writeVibration(ctx context.Context, v Vibration) ([motorRawLen]byte, error) {
	var zero [motorRawLen]byte
	if err := validateVibration(v, d.motorSlots); err != nil {
		return zero, err
	}
	out := d.motorRaw
	for i, slot := range d.motorSlots {
		out[1+slot] = encodeMotorPercent(clampPercent(v.Motors[i].Percent))
	}
	if v.ShutdownInfinite {
		copy(out[5:9], []byte{0xff, 0xff, 0xff, 0xff})
	} else {
		if v.ShutdownAfter < 0 {
			return zero, fmt.Errorf("golinker: shutdown time cannot be negative")
		}
		units := uint64(v.ShutdownAfter / shutdownUnit)
		if units > uint64(^uint32(0)) {
			return zero, fmt.Errorf("golinker: shutdown time too large")
		}
		binary.LittleEndian.PutUint32(out[5:9], uint32(units))
	}
	if _, err := d.requestPacked(ctx, opMotorWrite, out[:], 0); err != nil {
		return zero, fmt.Errorf("golinker: write motors: %w", err)
	}
	return out, nil
}

// WriteVibration writes motor percentages and updates the device cache on
// success, preserving the inactivity shutdown field.
func (d *Device) WriteVibration(ctx context.Context, vibration Vibration) error {
	next := normalizeVibration(vibration.clone())
	return d.submit(ctx, func() error {
		raw, err := d.writeVibration(ctx, next)
		if err != nil {
			return err
		}
		d.vibration = next
		d.motorRaw = raw
		return nil
	})
}

// ResetVibration sets all detected motors to VibrationDefault (0.5).
func (d *Device) ResetVibration(ctx context.Context) error {
	return d.submit(ctx, func() error {
		next := d.vibration.clone()
		for i := range next.Motors {
			next.Motors[i].Percent = VibrationDefault
		}
		raw, err := d.writeVibration(ctx, next)
		if err != nil {
			return err
		}
		d.vibration = next
		d.motorRaw = raw
		return nil
	})
}
