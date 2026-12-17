package golinker

import (
	"context"
	"fmt"
	"slices"
)

type TurboMode string

const (
	TurboModeOff    TurboMode = "off"
	TurboModeManual TurboMode = "manual"
	TurboModeAuto   TurboMode = "auto"
)

// TurboSpeed is the rapid-fire rate sent to the controller (Hz).
type TurboSpeed byte

const (
	// TurboSpeedMin and TurboSpeedMax bound the custom speed range accepted by
	// WriteTurboMapping.
	TurboSpeedMin TurboSpeed = 1
	TurboSpeedMax TurboSpeed = 30

	TurboSpeedSlow   TurboSpeed = 10
	TurboSpeedMedium TurboSpeed = 20
	TurboSpeedQuick  TurboSpeed = 30
)

type TurboMappingEntry struct {
	Button Button
	Mode   TurboMode
}

type TurboMapping struct {
	Entries []TurboMappingEntry
	Speed   TurboSpeed
}

func (m TurboMapping) clone() TurboMapping {
	return TurboMapping{
		Entries: append([]TurboMappingEntry(nil), m.Entries...),
		Speed:   m.Speed,
	}
}

const (
	codeTurboKeys     = 0xb0 // 0xB0 [chunk, 4]
	codeTurboSettings = 0xb4 // 0xB4 [0]
	opTurboWrite      = 0x34
	turboRawLen       = 14
)

func decodeTurboSegment(data []byte, count int) ([]byte, int, error) {
	var keys []byte
	pos := 0
	for len(keys) < count {
		if pos >= len(data) {
			return nil, pos, fmt.Errorf("golinker: truncated turbo key list")
		}
		v := data[pos]
		pos++
		if v&0x80 == 0 {
			keys = append(keys, v)
			continue
		}
		n := int(v&0x7f) - 1
		if len(keys) == 0 || n < 0 {
			return nil, pos, fmt.Errorf("golinker: invalid turbo RLE byte 0x%02x", v)
		}
		last := keys[len(keys)-1]
		for i := 0; i < n && len(keys) < count; i++ {
			last++
			keys = append(keys, last)
		}
	}
	return keys, pos, nil
}

func buttonsFromCodes(codes []byte) []Button {
	out := make([]Button, len(codes))
	for i, code := range codes {
		out[i] = buttonFromCode(code)
	}
	return out
}

// readTurboKeys reads the supported turbo buttons and the auto-capable subset.
func (d *Device) readTurboKeys(ctx context.Context) (supported, autoCapable []byte, err error) {
	f, err := d.requestSimple(ctx, codeTurboKeys, []byte{0, 4}, true)
	if err != nil {
		return nil, nil, err
	}
	if len(f.Payload) < 2 {
		return nil, nil, fmt.Errorf("golinker: short turbo key response: %x", f.Payload)
	}
	total := int(f.Payload[0])
	data := append([]byte(nil), f.Payload[1:]...)
	chunk := 1
	for len(data) < total {
		if chunk > 16 {
			return nil, nil, fmt.Errorf("golinker: turbo key read exceeded chunk limit")
		}
		part, err := d.requestSimple(ctx, codeTurboKeys, []byte{byte(chunk), 4}, true)
		if err != nil {
			return nil, nil, fmt.Errorf("golinker: turbo key chunk %d: %w", chunk, err)
		}
		if len(part.Payload) == 0 {
			break
		}
		data = append(data, part.Payload...)
		chunk++
	}
	if len(data) < 1 {
		return nil, nil, fmt.Errorf("golinker: empty turbo key payload")
	}
	count := int(data[0])
	supported, n, err := decodeTurboSegment(data[1:], count)
	if err != nil {
		return nil, nil, err
	}
	pos := 1 + n
	if pos >= len(data) {
		return supported, nil, nil
	}
	autoCount := int(data[pos])
	if autoCount == 0 {
		return supported, nil, nil
	}
	if pos+1 > len(data) {
		return nil, nil, fmt.Errorf("golinker: truncated turbo auto key list")
	}
	autoCapable, _, err = decodeTurboSegment(data[pos+1:], autoCount)
	if err != nil {
		return nil, nil, err
	}
	return supported, autoCapable, nil
}

func turboModeAtIndex(raw [turboRawLen]byte, index int) TurboMode {
	if index < 0 || index >= 24 {
		return TurboModeOff
	}
	mode := TurboModeOff
	if raw[4+index/8]&(1<<uint(index%8)) != 0 {
		mode = TurboModeManual
	}
	if raw[7+index/8]&(1<<uint(index%8)) != 0 {
		mode = TurboModeAuto
	}
	return mode
}

// readTurboMapping reads the supported buttons and current 14-byte turbo
// configuration, preserving undecoded bytes in raw. Must run from the worker.
func (d *Device) readTurboMapping(ctx context.Context) (TurboMapping, [turboRawLen]byte, []Button, []Button, error) {
	supportedRaw, autoRaw, err := d.readTurboKeys(ctx)
	if err != nil {
		return TurboMapping{}, [turboRawLen]byte{}, nil, nil, fmt.Errorf("turbo keys: %w", err)
	}
	f, err := d.requestSimple(ctx, codeTurboSettings, []byte{0}, true)
	if err != nil {
		return TurboMapping{}, [turboRawLen]byte{}, nil, nil, fmt.Errorf("turbo settings: %w", err)
	}
	if len(f.Payload) < turboRawLen {
		return TurboMapping{}, [turboRawLen]byte{}, nil, nil, fmt.Errorf("golinker: turbo settings too short: %d", len(f.Payload))
	}
	var raw [turboRawLen]byte
	copy(raw[:], f.Payload[:turboRawLen])
	supported := buttonsFromCodes(supportedRaw)
	m := TurboMapping{
		Speed:   clampTurboSpeed(TurboSpeed(raw[1])),
		Entries: make([]TurboMappingEntry, len(supported)),
	}
	for i, b := range supported {
		m.Entries[i] = TurboMappingEntry{Button: b, Mode: turboModeAtIndex(raw, i)}
	}
	return m, raw, supported, buttonsFromCodes(autoRaw), nil
}

// ReadTurboMapping returns a copy of the turbo mapping loaded by Open.
func (d *Device) ReadTurboMapping(ctx context.Context) (TurboMapping, error) {
	var out TurboMapping
	err := d.submit(ctx, func() error {
		out = d.turbo.clone()
		return nil
	})
	return out, err
}

func turboModeValid(mode TurboMode) bool {
	switch mode {
	case TurboModeOff, TurboModeManual, TurboModeAuto:
		return true
	}
	return false
}

func clampTurboSpeed(speed TurboSpeed) TurboSpeed {
	if speed < TurboSpeedMin {
		return TurboSpeedMin
	}
	if speed > TurboSpeedMax {
		return TurboSpeedMax
	}
	return speed
}

// writeTurboMapping validates mapping against the cached layout and writes the
// 14-byte turbo record. Must run from the worker.
func (d *Device) writeTurboMapping(ctx context.Context, mapping TurboMapping) ([turboRawLen]byte, error) {
	var zero [turboRawLen]byte
	if len(d.turboSupported) == 0 {
		return zero, fmt.Errorf("golinker: turbo supported keys not loaded")
	}
	if len(mapping.Entries) != len(d.turboSupported) {
		return zero, fmt.Errorf("golinker: turbo mapping has %d entries, device supports %d", len(mapping.Entries), len(d.turboSupported))
	}
	out := d.turboRaw
	out[1] = byte(clampTurboSpeed(mapping.Speed))
	out[4], out[5], out[6] = 0, 0, 0
	out[7], out[8], out[9] = 0, 0, 0
	for i, e := range mapping.Entries {
		if e.Button != d.turboSupported[i] {
			return zero, fmt.Errorf("golinker: turbo position %d is %q, want %q", i, e.Button, d.turboSupported[i])
		}
		if !turboModeValid(e.Mode) {
			return zero, fmt.Errorf("golinker: invalid turbo mode %q for %q", e.Mode, e.Button)
		}
		if i >= 24 {
			continue
		}
		switch e.Mode {
		case TurboModeManual:
			out[4+i/8] |= 1 << uint(i%8)
		case TurboModeAuto:
			if len(d.turboAuto) > 0 && !slices.Contains(d.turboAuto, e.Button) {
				return zero, fmt.Errorf("golinker: %q does not support auto turbo", e.Button)
			}
			out[7+i/8] |= 1 << uint(i%8)
		}
	}
	out[12], out[13] = out[10], out[11]
	if _, err := d.requestPacked(ctx, opTurboWrite, out[:], 0); err != nil {
		return zero, fmt.Errorf("golinker: write turbo: %w", err)
	}
	return out, nil
}

// WriteTurboMapping writes the full turbo configuration and updates the device
// cache on success.
func (d *Device) WriteTurboMapping(ctx context.Context, mapping TurboMapping) error {
	next := mapping.clone()
	next.Speed = clampTurboSpeed(next.Speed)
	return d.submit(ctx, func() error {
		raw, err := d.writeTurboMapping(ctx, next)
		if err != nil {
			return err
		}
		d.turbo = next
		d.turboRaw = raw
		return nil
	})
}

// ResetTurboMapping disables turbo for every button while preserving the
// current speed and undecoded fields.
func (d *Device) ResetTurboMapping(ctx context.Context) error {
	return d.submit(ctx, func() error {
		next := d.turbo.clone()
		for i := range next.Entries {
			next.Entries[i].Mode = TurboModeOff
		}
		raw, err := d.writeTurboMapping(ctx, next)
		if err != nil {
			return err
		}
		d.turbo = next
		d.turboRaw = raw
		return nil
	})
}
