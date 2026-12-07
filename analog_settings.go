package golinker

import (
	"context"
	"fmt"
)

const (
	codeStickSettingsRead    = 0xb1 // stick settings read
	codeTriggerSettingsRead  = 0xb2 // trigger settings read
	opStickSettingsWrite     = 0x31 // stick settings write
	opTriggerSettingsWrite   = 0x32 // trigger settings write
	analogSettingsPayloadLen = 15
	analogSettingsMarker     = 14
)

// StickSideSettings is one side of the on-device rocker/joystick profile.
// Center, Range and Curve are raw firmware values. They are intentionally not
// converted to physical units because firmware revisions use different scales.
type StickSideSettings struct {
	Center  byte    `json:"center"`
	Range   byte    `json:"range"`
	Curve   [4]byte `json:"curve"`
	InvertX bool    `json:"invert_x"`
	InvertY bool    `json:"invert_y"`
}

// StickSettings is the persistent rocker/joystick configuration. Raw preserves
// bytes not yet decoded. Swap exchanges the left and right sticks.
type StickSettings struct {
	Left  StickSideSettings              `json:"left"`
	Right StickSideSettings              `json:"right"`
	Swap  bool                           `json:"swap"`
	Raw   [analogSettingsPayloadLen]byte `json:"-"`
}

func decodeStickSide(raw []byte, offset int, flags byte) StickSideSettings {
	s := StickSideSettings{
		Center: raw[offset], Range: raw[offset+1],
		InvertX: flags&0x01 != 0, InvertY: flags&0x02 != 0,
	}
	copy(s.Curve[:], raw[offset+2:offset+6])
	return s
}

// ParseStickSettings decodes the 15-byte code-177 payload.
func ParseStickSettings(payload []byte) (*StickSettings, error) {
	if len(payload) < analogSettingsPayloadLen {
		return nil, fmt.Errorf("golinker: stick settings too short: got %d, want >= %d", len(payload), analogSettingsPayloadLen)
	}
	if payload[0] != analogSettingsMarker {
		return nil, fmt.Errorf("golinker: unexpected stick settings marker 0x%02x", payload[0])
	}
	s := &StickSettings{
		Left:  decodeStickSide(payload, 1, payload[7]),
		Right: decodeStickSide(payload, 8, payload[14]),
		Swap:  payload[7]&0x04 != 0 || payload[14]&0x04 != 0,
	}
	copy(s.Raw[:], payload[:analogSettingsPayloadLen])
	return s, nil
}

// Encode serializes stick settings, preserving unknown raw bytes.
func (s StickSettings) Encode() []byte {
	out := s.Raw
	if out[0] == 0 {
		out[0] = analogSettingsMarker
	}
	putStickSide := func(offset int, side StickSideSettings, flags *byte) {
		out[offset], out[offset+1] = side.Center, side.Range
		copy(out[offset+2:offset+6], side.Curve[:])
		*flags &^= 0x03
		if side.InvertX {
			*flags |= 0x01
		}
		if side.InvertY {
			*flags |= 0x02
		}
	}
	putStickSide(1, s.Left, &out[7])
	putStickSide(8, s.Right, &out[14])
	if s.Swap {
		out[7] |= 0x04
		out[14] |= 0x04
	} else {
		out[7] &^= 0x04
		out[14] &^= 0x04
	}
	return append([]byte(nil), out[:]...)
}

// TriggerSideSettings is one side of the persistent trigger profile.
type TriggerSideSettings struct {
	Center byte    `json:"center"`
	Range  byte    `json:"range"`
	Curve  [4]byte `json:"curve"`
}

// TriggerSettings is the persistent trigger configuration. Swap exchanges the
// analog trigger curves.
type TriggerSettings struct {
	Left  TriggerSideSettings            `json:"left"`
	Right TriggerSideSettings            `json:"right"`
	Swap  bool                           `json:"swap"`
	Raw   [analogSettingsPayloadLen]byte `json:"-"`
}

// ParseTriggerSettings decodes the 15-byte code-178 payload.
func ParseTriggerSettings(payload []byte) (*TriggerSettings, error) {
	if len(payload) < analogSettingsPayloadLen {
		return nil, fmt.Errorf("golinker: trigger settings too short: got %d, want >= %d", len(payload), analogSettingsPayloadLen)
	}
	if payload[0] != analogSettingsMarker {
		return nil, fmt.Errorf("golinker: unexpected trigger settings marker 0x%02x", payload[0])
	}
	s := &TriggerSettings{}
	s.Left = TriggerSideSettings{Center: payload[1], Range: payload[2]}
	copy(s.Left.Curve[:], payload[3:7])
	s.Right = TriggerSideSettings{Center: payload[8], Range: payload[9]}
	copy(s.Right.Curve[:], payload[10:14])
	s.Swap = payload[7]&0x04 != 0 || payload[14]&0x04 != 0
	copy(s.Raw[:], payload[:analogSettingsPayloadLen])
	return s, nil
}

// Encode serializes trigger settings, preserving unknown raw bytes.
func (s TriggerSettings) Encode() []byte {
	out := s.Raw
	if out[0] == 0 {
		out[0] = analogSettingsMarker
	}
	put := func(offset int, side TriggerSideSettings, flags *byte) {
		out[offset], out[offset+1] = side.Center, side.Range
		copy(out[offset+2:offset+6], side.Curve[:])
		if s.Swap {
			*flags |= 0x04
		} else {
			*flags &^= 0x04
		}
	}
	put(1, s.Left, &out[7])
	put(8, s.Right, &out[14])
	return append([]byte(nil), out[:]...)
}

// ReadStickSettings reads code 177. The values are persistent profile settings.
func (d *Device) ReadStickSettings(ctx context.Context) (*StickSettings, error) {
	f, err := d.requestSimple(ctx, codeStickSettingsRead, []byte{0}, true)
	if err != nil {
		return nil, err
	}
	return ParseStickSettings(f.Payload)
}

// WriteStickSettings writes code 0x31 and waits for the controller's response.
func (d *Device) WriteStickSettings(ctx context.Context, settings StickSettings) error {
	_, err := d.requestPacked(ctx, opStickSettingsWrite, settings.Encode(), 0, true)
	if err != nil {
		return fmt.Errorf("golinker: write stick settings: %w", err)
	}
	return nil
}

// ReadTriggerSettings reads code 178. The values are persistent profile settings.
func (d *Device) ReadTriggerSettings(ctx context.Context) (*TriggerSettings, error) {
	f, err := d.requestSimple(ctx, codeTriggerSettingsRead, []byte{0}, true)
	if err != nil {
		return nil, err
	}
	return ParseTriggerSettings(f.Payload)
}

// WriteTriggerSettings writes code 0x32 and waits for the controller's response.
func (d *Device) WriteTriggerSettings(ctx context.Context, settings TriggerSettings) error {
	_, err := d.requestPacked(ctx, opTriggerSettingsWrite, settings.Encode(), 0, true)
	if err != nil {
		return fmt.Errorf("golinker: write trigger settings: %w", err)
	}
	return nil
}
