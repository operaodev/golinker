package golinker

import (
	"context"
	"fmt"
)

// AnalogCurve is one response curve as [x1, y1, x2, y2] in a 0..255 grid.
// The response runs from (0, 0) through both points to (255, 255).
type AnalogCurve [4]byte

var (
	AnalogCurveDefault = AnalogCurve{85, 85, 170, 170}
	AnalogCurveQuick   = AnalogCurve{35, 35, 136, 204}
	AnalogCurveSlow    = AnalogCurve{35, 35, 219, 145}
	AnalogCurveSmooth  = AnalogCurve{142, 142, 220, 157}
	AnalogCurveFine    = AnalogCurve{67, 67, 72, 106}
)

// Valid reports whether the control points are ordered and the response starts
// at zero.
func (c AnalogCurve) Valid() bool {
	x1, y1, x2, y2 := c[0], c[1], c[2], c[3]
	if x1 > x2 || y1 > y2 {
		return false
	}
	return x1 != 0 || y1 == 0
}

type TriggerSide struct {
	Center byte
	Range  byte
	Curve  AnalogCurve
}

type Triggers struct {
	Left     TriggerSide
	Right    TriggerSide
	Exchange bool
}

func (t Triggers) clone() Triggers {
	return t
}

const (
	codeTriggerSettingsRead = 0xb2
	opTriggerSettingsWrite  = 0x32
	triggerRawLen           = 15
	triggerMarker           = 14
	triggerExchangeFlag     = 0x04

	analogDefaultCenter byte = 2
	analogDefaultRange  byte = 2
)

func parseTriggerPayload(payload []byte) (Triggers, [triggerRawLen]byte, error) {
	var raw [triggerRawLen]byte
	if len(payload) < triggerRawLen {
		return Triggers{}, raw, fmt.Errorf("golinker: trigger settings too short: got %d bytes, want >= %d", len(payload), triggerRawLen)
	}
	if payload[0] != triggerMarker {
		return Triggers{}, raw, fmt.Errorf("golinker: unexpected trigger settings marker 0x%02x", payload[0])
	}
	copy(raw[:], payload[:triggerRawLen])
	var t Triggers
	t.Left = TriggerSide{
		Center: payload[1],
		Range:  payload[2],
		Curve:  AnalogCurve{payload[3], payload[4], payload[5], payload[6]},
	}
	t.Right = TriggerSide{
		Center: payload[8],
		Range:  payload[9],
		Curve:  AnalogCurve{payload[10], payload[11], payload[12], payload[13]},
	}
	t.Exchange = payload[7]&triggerExchangeFlag != 0 || payload[14]&triggerExchangeFlag != 0
	return t, raw, nil
}

func (d *Device) readTriggers(ctx context.Context) (Triggers, [triggerRawLen]byte, error) {
	f, err := d.requestSimple(ctx, codeTriggerSettingsRead, []byte{0}, true)
	if err != nil {
		return Triggers{}, [triggerRawLen]byte{}, err
	}
	t, raw, err := parseTriggerPayload(f.Payload)
	if err != nil {
		return Triggers{}, [triggerRawLen]byte{}, err
	}
	return t, raw, nil
}

func validateTriggers(t Triggers) error {
	if !t.Left.Curve.Valid() {
		return fmt.Errorf("golinker: invalid left trigger curve %v", [4]byte(t.Left.Curve))
	}
	if !t.Right.Curve.Valid() {
		return fmt.Errorf("golinker: invalid right trigger curve %v", [4]byte(t.Right.Curve))
	}
	return nil
}

// encodeTriggers builds the 15-byte payload preserving undecoded flag bits
// and raw fields.
func (d *Device) encodeTriggers(t Triggers) [triggerRawLen]byte {
	out := d.triggerRaw
	out[0] = triggerMarker
	out[1], out[2] = t.Left.Center, t.Left.Range
	copy(out[3:7], t.Left.Curve[:])
	out[8], out[9] = t.Right.Center, t.Right.Range
	copy(out[10:14], t.Right.Curve[:])
	if t.Exchange {
		out[7] |= triggerExchangeFlag
		out[14] |= triggerExchangeFlag
	} else {
		out[7] &^= triggerExchangeFlag
		out[14] &^= triggerExchangeFlag
	}
	return out
}

// ReadTriggers returns a copy of the trigger settings loaded by Open.
func (d *Device) ReadTriggers(ctx context.Context) (Triggers, error) {
	var out Triggers
	err := d.submit(ctx, func() error {
		out = d.triggers.clone()
		return nil
	})
	return out, err
}

func (d *Device) writeTriggers(ctx context.Context, triggers Triggers) ([triggerRawLen]byte, error) {
	if err := validateTriggers(triggers); err != nil {
		return [triggerRawLen]byte{}, err
	}
	out := d.encodeTriggers(triggers)
	if _, err := d.requestPacked(ctx, opTriggerSettingsWrite, out[:], 0); err != nil {
		return [triggerRawLen]byte{}, fmt.Errorf("golinker: write triggers: %w", err)
	}
	return out, nil
}

// WriteTriggers writes the trigger settings and updates the device cache on
// success.
func (d *Device) WriteTriggers(ctx context.Context, triggers Triggers) error {
	next := triggers.clone()
	return d.submit(ctx, func() error {
		raw, err := d.writeTriggers(ctx, next)
		if err != nil {
			return err
		}
		d.triggers = next
		d.triggerRaw = raw
		return nil
	})
}

// ResetTriggers restores both triggers to the default center, range, curve and
// clears Exchange.
func (d *Device) ResetTriggers(ctx context.Context) error {
	return d.submit(ctx, func() error {
		reset := Triggers{
			Left: TriggerSide{
				Center: analogDefaultCenter,
				Range:  analogDefaultRange,
				Curve:  AnalogCurveDefault,
			},
			Right: TriggerSide{
				Center: analogDefaultCenter,
				Range:  analogDefaultRange,
				Curve:  AnalogCurveDefault,
			},
		}
		raw, err := d.writeTriggers(ctx, reset)
		if err != nil {
			return err
		}
		d.triggers = reset
		d.triggerRaw = raw
		return nil
	})
}
