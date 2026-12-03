package golinker

import (
	"context"
	"fmt"
)

const (
	codeTurboKeys     = 0xb0 // 0xB0 [chunk,4]
	codeTurboSettings = 0xb4 // 0xB4 [0]
	opTurboWrite      = 0x34 // p0()
	turboRawLen       = 14
)

// TurboMode is the per-button combo mode.
type TurboMode uint8

const (
	TurboNone TurboMode = iota
	TurboManual
	TurboAutomatic
)

// TurboKey is one supported turbo button and its mode.
type TurboKey struct {
	Key  KeyCode   `json:"key"`
	Mode TurboMode `json:"mode"`
}

// TurboSettings is the persistent combo configuration.
type TurboSettings struct {
	Length     byte              `json:"length"`
	Speed      byte              `json:"speed"`
	GlobalKeys [2]KeyCode        `json:"global_keys"`
	Supported  []KeyCode         `json:"supported"`
	Keys       []TurboKey        `json:"keys"`
	Raw        [turboRawLen]byte `json:"-"`
}

func decodeTurboSegment(data []byte, count int) ([]KeyCode, int, error) {
	var keys []KeyCode
	pos := 0
	for len(keys) < count {
		if pos >= len(data) {
			return nil, pos, fmt.Errorf("golinker: truncated turbo key list")
		}
		v := data[pos]
		pos++
		if v&0x80 == 0 {
			keys = append(keys, KeyCode(v))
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

func (d *Device) readTurboKeys(ctx context.Context) (supported, autoCapable []KeyCode, err error) {
	f, err := d.requestSimple(ctx, codeTurboKeys, []byte{0, 4}, true)
	if err != nil {
		return nil, nil, err
	}
	if len(f.Payload) < 2 {
		return nil, nil, fmt.Errorf("golinker: short turbo key response")
	}
	total := int(f.Payload[0])
	data := append([]byte(nil), f.Payload[1:]...)
	for chunk := 1; len(data) < total; chunk++ {
		if chunk > 16 {
			return nil, nil, fmt.Errorf("golinker: turbo key read exceeded chunk limit")
		}
		part, err := d.requestSimple(ctx, codeTurboKeys, []byte{byte(chunk), 4}, true)
		if err != nil {
			return nil, nil, err
		}
		if len(part.Payload) == 0 {
			break
		}
		data = append(data, part.Payload...)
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
	autoCapable, _, err = decodeTurboSegment(data[pos+1:], autoCount)
	if err != nil {
		return nil, nil, err
	}
	return supported, autoCapable, nil
}

// ReadTurboSettings reads the supported key list and the full combo payload.
func (d *Device) ReadTurboSettings(ctx context.Context) (*TurboSettings, error) {
	supported, _, err := d.readTurboKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("golinker: turbo keys: %w", err)
	}
	f, err := d.requestSimple(ctx, codeTurboSettings, []byte{0}, true)
	if err != nil {
		return nil, fmt.Errorf("golinker: turbo settings: %w", err)
	}
	if len(f.Payload) < turboRawLen {
		return nil, fmt.Errorf("golinker: turbo settings too short: %d", len(f.Payload))
	}
	t := &TurboSettings{Supported: supported, Length: f.Payload[0], Speed: f.Payload[1]}
	t.GlobalKeys[0], t.GlobalKeys[1] = KeyCode(f.Payload[2]), KeyCode(f.Payload[3])
	for i := 0; i < len(supported) && i < 24; i++ {
		mode := TurboNone
		if f.Payload[4+i/8]&(1<<uint(i%8)) != 0 {
			mode = TurboManual
		}
		if f.Payload[7+i/8]&(1<<uint(i%8)) != 0 {
			mode = TurboAutomatic
		}
		t.Keys = append(t.Keys, TurboKey{Key: supported[i], Mode: mode})
	}
	copy(t.Raw[:], f.Payload[:turboRawLen])
	return t, nil
}

func setBit24(buf []byte, index int) {
	if index >= 0 && index < 24 {
		buf[index/8] |= 1 << uint(index%8)
	}
}

// Encode builds the 14-byte opcode 0x34 payload.
func (t TurboSettings) Encode() ([]byte, error) {
	if len(t.Supported) == 0 {
		return nil, fmt.Errorf("golinker: turbo has no supported keys")
	}
	out := t.Raw
	if out[0] == 0 {
		out[0] = byte(len(t.Supported))
	}
	out[1] = t.Speed
	out[2], out[3] = byte(t.GlobalKeys[0]), byte(t.GlobalKeys[1])
	out[4], out[5], out[6] = 0, 0, 0
	out[7], out[8], out[9] = 0, 0, 0
	for _, k := range t.Keys {
		index := -1
		for i, supported := range t.Supported {
			if supported == k.Key {
				index = i
				break
			}
		}
		if index < 0 {
			continue
		}
		switch k.Mode {
		case TurboManual:
			setBit24(out[4:7], index)
		case TurboAutomatic:
			setBit24(out[7:10], index)
		}
	}
	// Bytes 10/11 are duplicated in 12/13 by the app.
	out[12], out[13] = out[10], out[11]
	return append([]byte(nil), out[:]...), nil
}

// WriteTurboSettings writes the persistent combo configuration.
func (d *Device) WriteTurboSettings(ctx context.Context, t TurboSettings) error {
	payload, err := t.Encode()
	if err != nil {
		return err
	}
	if _, err := d.requestPacked(ctx, opTurboWrite, payload, 0, true); err != nil {
		return fmt.Errorf("golinker: write turbo: %w", err)
	}
	return nil
}
