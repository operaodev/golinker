package golinker

import (
	"context"
	"fmt"
)

const (
	codeLightingRead  = 183  // 0xB7 q()/m0()
	opLightingWrite   = 0x37 // l0()
	lightingChunkSize = 15
)

// ReadLights reads all lighting zones (code 183, 6 bytes per zone).
//
// The first response starts with the total byte count. The app then asks for
// chunks 1..n; this method follows that same sequence.
func (d *Device) ReadLights(ctx context.Context) ([]Light, error) {
	first, err := d.requestSimple(ctx, codeLightingRead, []byte{0}, true)
	if err != nil {
		return nil, err
	}
	if len(first.Payload) == 0 {
		return nil, fmt.Errorf("golinker: empty lighting response")
	}
	total := int(first.Payload[0])
	data := append([]byte(nil), first.Payload[1:]...)
	if total < 6 || total%6 != 0 || total > 24 {
		return nil, fmt.Errorf("golinker: invalid lighting byte count %d", total)
	}
	for chunk := 1; len(data) < total; chunk++ {
		if chunk > 8 {
			return nil, fmt.Errorf("golinker: lighting read exceeded chunk limit (%d/%d bytes)", len(data), total)
		}
		f, err := d.requestSimple(ctx, codeLightingRead, []byte{byte(chunk)}, true)
		if err != nil {
			return nil, fmt.Errorf("golinker: lighting chunk %d: %w", chunk, err)
		}
		if len(f.Payload) == 0 {
			return nil, fmt.Errorf("golinker: empty lighting chunk %d", chunk)
		}
		data = append(data, f.Payload...)
	}
	if len(data) < total {
		return nil, fmt.Errorf("golinker: short lighting read: got %d of %d bytes", len(data), total)
	}
	data = data[:total]
	lights := make([]Light, 0, total/6)
	for i := 0; i < total/6; i++ {
		lights = append(lights, lightFromWire(i+1, data[i*6:(i+1)*6]))
	}
	return lights, nil
}

func validateLights(lights []Light) error {
	if len(lights) == 0 || len(lights) > 4 {
		return fmt.Errorf("golinker: lighting zone count must be 1..4, got %d", len(lights))
	}
	for i, l := range lights {
		if l.R < 0 || l.R > 255 || l.G < 0 || l.G > 255 || l.B < 0 || l.B > 255 {
			return fmt.Errorf("golinker: light %d RGB out of range", i+1)
		}
		if l.Brightness < 0 || l.Brightness > 255 {
			return fmt.Errorf("golinker: light %d brightness out of range", i+1)
		}
	}
	return nil
}

// WriteLights stores one or more lighting zones (opcode 0x37).
func (d *Device) WriteLights(ctx context.Context, lights []Light) error {
	if err := validateLights(lights); err != nil {
		return err
	}
	data := make([]byte, 0, 1+6*len(lights))
	data = append(data, byte(6*len(lights)))
	for _, l := range lights {
		data = append(data, l.wire()...)
	}
	for chunk := 0; len(data) > 0; chunk++ {
		n := len(data)
		if n > lightingChunkSize {
			n = lightingChunkSize
		}
		part := append([]byte(nil), data[:n]...)
		data = data[n:]
		if _, err := d.requestPacked(ctx, opLightingWrite, part, uint8(chunk), true); err != nil {
			return fmt.Errorf("golinker: lighting chunk %d: %w", chunk, err)
		}
	}
	return nil
}
