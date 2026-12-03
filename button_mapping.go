package golinker

import (
	"context"
	"fmt"
)

const (
	codePhysicalKeysRead = 0xb0 // 0xB0 [chunk,3] A()/i0 path
	codeMappingsRead     = 0xb6 // 0xB6 [chunk] y()/f0 path
	opMappingsWrite      = 0x36 // k0()
	mappingChunkSize     = 15
)

// ButtonMapping maps one physical input key to its output key.
type ButtonMapping struct {
	Input  KeyCode `json:"input"`
	Output KeyCode `json:"output"`
}

// ButtonMappings is the ordered Change Key table.
type ButtonMappings struct {
	Pairs    []ButtonMapping `json:"pairs"`
	Physical []KeyCode       `json:"physical"`
}

func decodeKeyRLE(data []byte) ([]KeyCode, error) {
	keys := make([]KeyCode, 0, len(data))
	for _, v := range data {
		if v&0x80 == 0 {
			keys = append(keys, KeyCode(v))
			continue
		}
		n := int(v&0x7f) - 1
		if len(keys) == 0 || n < 0 {
			return nil, fmt.Errorf("golinker: invalid key RLE byte 0x%02x", v)
		}
		last := keys[len(keys)-1]
		for i := 0; i < n; i++ {
			last++
			keys = append(keys, last)
		}
	}
	return keys, nil
}

// readPhysicalKeys reads the ordered list of physical input key codes.
func (d *Device) readPhysicalKeys(ctx context.Context) ([]KeyCode, error) {
	f, err := d.requestSimple(ctx, codePhysicalKeysRead, []byte{0, 3}, true)
	if err != nil {
		return nil, err
	}
	if len(f.Payload) < 2 {
		return nil, fmt.Errorf("golinker: short physical-key response: %x", f.Payload)
	}
	total := int(f.Payload[0])
	data := append([]byte(nil), f.Payload[2:]...)
	for chunk := 1; 1+len(data) < total; chunk++ {
		if chunk > 32 {
			return nil, fmt.Errorf("golinker: physical-key read exceeded chunk limit")
		}
		part, err := d.requestSimple(ctx, codePhysicalKeysRead, []byte{byte(chunk), 3}, true)
		if err != nil {
			return nil, fmt.Errorf("golinker: physical-key chunk %d: %w", chunk, err)
		}
		if len(part.Payload) == 0 {
			break
		}
		data = append(data, part.Payload...)
	}
	return decodeKeyRLE(data)
}

// readMappings reads the ordered output key list. A zero-length response means
// no custom mapping is stored and outputs mirror the physical inputs.
func (d *Device) readMappings(ctx context.Context, physical []KeyCode) ([]KeyCode, error) {
	f, err := d.requestSimple(ctx, codeMappingsRead, []byte{0}, true)
	if err != nil {
		return nil, err
	}
	if len(f.Payload) == 0 {
		return nil, fmt.Errorf("golinker: empty mapping response")
	}
	total := int(f.Payload[0])
	if total == 0 && len(f.Payload) == 1 {
		return append([]KeyCode(nil), physical...), nil
	}
	data := append([]byte(nil), f.Payload[1:]...)
	for chunk := 1; len(data) < total; chunk++ {
		if chunk > 32 {
			return nil, fmt.Errorf("golinker: mapping read exceeded chunk limit")
		}
		part, err := d.requestSimple(ctx, codeMappingsRead, []byte{byte(chunk)}, true)
		if err != nil {
			return nil, fmt.Errorf("golinker: mapping chunk %d: %w", chunk, err)
		}
		if len(part.Payload) == 0 {
			break
		}
		data = append(data, part.Payload...)
	}
	out := make([]KeyCode, len(physical))
	for i := range out {
		if i < len(data) && data[i] != 0 {
			out[i] = KeyCode(data[i])
		} else {
			// Zero means "keep the physical key" in the mapping delta table.
			out[i] = physical[i]
		}
	}
	return out, nil
}

// ReadButtonMappings reads the physical key order and the current output map.
func (d *Device) ReadButtonMappings(ctx context.Context) (*ButtonMappings, error) {
	physical, err := d.readPhysicalKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("golinker: physical keys: %w", err)
	}
	outputs, err := d.readMappings(ctx, physical)
	if err != nil {
		return nil, fmt.Errorf("golinker: mappings: %w", err)
	}
	b := &ButtonMappings{Physical: physical, Pairs: make([]ButtonMapping, len(physical))}
	for i := range physical {
		b.Pairs[i] = ButtonMapping{Input: physical[i], Output: outputs[i]}
	}
	return b, nil
}

// WriteButtonMappings applies output mappings in physical-key order. Entries
// equal to their physical key are sent as zero/no-change, matching the app.
func (d *Device) WriteButtonMappings(ctx context.Context, mappings ButtonMappings) error {
	if len(mappings.Pairs) == 0 {
		return fmt.Errorf("golinker: empty button mapping")
	}
	physical := mappings.Physical
	if len(physical) == 0 {
		for _, p := range mappings.Pairs {
			physical = append(physical, p.Input)
		}
	}
	if len(physical) != len(mappings.Pairs) {
		return fmt.Errorf("golinker: physical and mapping lengths differ")
	}
	payload := make([]byte, 0, len(mappings.Pairs)+1)
	payload = append(payload, byte(len(mappings.Pairs)))
	for i, p := range mappings.Pairs {
		if p.Output == physical[i] {
			payload = append(payload, 0)
		} else {
			payload = append(payload, byte(p.Output))
		}
	}
	for chunk := 0; len(payload) > 0; chunk++ {
		n := len(payload)
		if n > mappingChunkSize {
			n = mappingChunkSize
		}
		part := append([]byte(nil), payload[:n]...)
		payload = payload[n:]
		if _, err := d.requestPacked(ctx, opMappingsWrite, part, uint8(chunk), true); err != nil {
			return fmt.Errorf("golinker: mapping chunk %d: %w", chunk, err)
		}
	}
	return nil
}
