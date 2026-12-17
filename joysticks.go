package golinker

import (
	"context"
	"fmt"
)

type JoystickSide struct {
	Center   byte
	Range    byte
	Curve    AnalogCurve
	ReverseX bool
	ReverseY bool
}

type Joysticks struct {
	Left     JoystickSide
	Right    JoystickSide
	Exchange bool
}

func (j Joysticks) clone() Joysticks {
	return j
}

const (
	codeStickSettingsRead = 0xb1
	opStickSettingsWrite  = 0x31
	joystickRawLen        = 15
	joystickMarker        = 14
	joystickReverseXFlag  = 0x01
	joystickReverseYFlag  = 0x02
	joystickExchangeFlag  = 0x04
)

func parseJoystickPayload(payload []byte) (Joysticks, [joystickRawLen]byte, error) {
	var raw [joystickRawLen]byte
	if len(payload) < joystickRawLen {
		return Joysticks{}, raw, fmt.Errorf("golinker: stick settings too short: got %d bytes, want >= %d", len(payload), joystickRawLen)
	}
	if payload[0] != joystickMarker {
		return Joysticks{}, raw, fmt.Errorf("golinker: unexpected stick settings marker 0x%02x", payload[0])
	}
	copy(raw[:], payload[:joystickRawLen])
	leftFlags := payload[7]
	rightFlags := payload[14]
	var j Joysticks
	j.Left = JoystickSide{
		Center:   payload[1],
		Range:    payload[2],
		Curve:    AnalogCurve{payload[3], payload[4], payload[5], payload[6]},
		ReverseX: leftFlags&joystickReverseXFlag != 0,
		ReverseY: leftFlags&joystickReverseYFlag != 0,
	}
	j.Right = JoystickSide{
		Center:   payload[8],
		Range:    payload[9],
		Curve:    AnalogCurve{payload[10], payload[11], payload[12], payload[13]},
		ReverseX: rightFlags&joystickReverseXFlag != 0,
		ReverseY: rightFlags&joystickReverseYFlag != 0,
	}
	j.Exchange = leftFlags&joystickExchangeFlag != 0 || rightFlags&joystickExchangeFlag != 0
	return j, raw, nil
}

func (d *Device) readJoysticks(ctx context.Context) (Joysticks, [joystickRawLen]byte, error) {
	f, err := d.requestSimple(ctx, codeStickSettingsRead, []byte{0}, true)
	if err != nil {
		return Joysticks{}, [joystickRawLen]byte{}, err
	}
	j, raw, err := parseJoystickPayload(f.Payload)
	if err != nil {
		return Joysticks{}, [joystickRawLen]byte{}, err
	}
	return j, raw, nil
}

func validateJoysticks(j Joysticks) error {
	if !j.Left.Curve.Valid() {
		return fmt.Errorf("golinker: invalid left stick curve %v", [4]byte(j.Left.Curve))
	}
	if !j.Right.Curve.Valid() {
		return fmt.Errorf("golinker: invalid right stick curve %v", [4]byte(j.Right.Curve))
	}
	return nil
}

// encodeJoysticks builds the 15-byte payload preserving unknown flag bits and
// raw fields.
func (d *Device) encodeJoysticks(j Joysticks) [joystickRawLen]byte {
	out := d.joystickRaw
	out[0] = joystickMarker
	out[1], out[2] = j.Left.Center, j.Left.Range
	copy(out[3:7], j.Left.Curve[:])
	out[8], out[9] = j.Right.Center, j.Right.Range
	copy(out[10:14], j.Right.Curve[:])

	updateFlags := func(flags *byte, side JoystickSide) {
		*flags &^= joystickReverseXFlag | joystickReverseYFlag | joystickExchangeFlag
		if side.ReverseX {
			*flags |= joystickReverseXFlag
		}
		if side.ReverseY {
			*flags |= joystickReverseYFlag
		}
		if j.Exchange {
			*flags |= joystickExchangeFlag
		}
	}
	updateFlags(&out[7], j.Left)
	updateFlags(&out[14], j.Right)
	return out
}

// ReadJoysticks returns a copy of the joystick configuration loaded by Open.
func (d *Device) ReadJoysticks(ctx context.Context) (Joysticks, error) {
	var out Joysticks
	err := d.submit(ctx, func() error {
		out = d.joysticks.clone()
		return nil
	})
	return out, err
}

func (d *Device) writeJoysticks(ctx context.Context, joysticks Joysticks) ([joystickRawLen]byte, error) {
	if err := validateJoysticks(joysticks); err != nil {
		return [joystickRawLen]byte{}, err
	}
	out := d.encodeJoysticks(joysticks)
	if _, err := d.requestPacked(ctx, opStickSettingsWrite, out[:], 0); err != nil {
		return [joystickRawLen]byte{}, fmt.Errorf("golinker: write joysticks: %w", err)
	}
	return out, nil
}

// WriteJoysticks writes the joystick configuration and updates the device
// cache on success.
func (d *Device) WriteJoysticks(ctx context.Context, joysticks Joysticks) error {
	next := joysticks.clone()
	return d.submit(ctx, func() error {
		raw, err := d.writeJoysticks(ctx, next)
		if err != nil {
			return err
		}
		d.joysticks = next
		d.joystickRaw = raw
		return nil
	})
}

// ResetJoysticks restores both sticks to the default center, range and curve,
// clearing ReverseX, ReverseY and Exchange.
func (d *Device) ResetJoysticks(ctx context.Context) error {
	return d.submit(ctx, func() error {
		reset := Joysticks{
			Left: JoystickSide{
				Center: analogDefaultCenter,
				Range:  analogDefaultRange,
				Curve:  AnalogCurveDefault,
			},
			Right: JoystickSide{
				Center: analogDefaultCenter,
				Range:  analogDefaultRange,
				Curve:  AnalogCurveDefault,
			},
		}
		raw, err := d.writeJoysticks(ctx, reset)
		if err != nil {
			return err
		}
		d.joysticks = reset
		d.joystickRaw = raw
		return nil
	})
}
