package golinker

import (
	"context"
	"fmt"
)

type RGB struct {
	R uint8
	G uint8
	B uint8
}

type Lighting struct {
	Color      RGB
	Breathing  bool
	Brightness uint8
	Speed      uint16
}

type LightingZones struct {
	Entries []Lighting
}

func (z LightingZones) clone() LightingZones {
	return LightingZones{Entries: append([]Lighting(nil), z.Entries...)}
}

const (
	codeLightingRead  = 0xb7
	opLightingWrite   = 0x37
	lightingBlockSize = 6
	lightingChunkSize = 15
	lightingMaxSpeed  = 2047
)

func lightingFromWire(data []byte) Lighting {
	speed := uint16(data[3]) | uint16((data[4]>>4)&0x07)<<8
	return Lighting{
		Color: RGB{
			R: data[0],
			G: data[1],
			B: data[2],
		},
		Breathing:  data[4]&0x80 != 0,
		Brightness: data[5],
		Speed:      speed,
	}
}

func (l Lighting) wire() []byte {
	var breath byte
	if l.Breathing {
		breath = 0x80
	}
	return []byte{
		l.Color.R,
		l.Color.G,
		l.Color.B,
		byte(l.Speed & 0xff),
		byte((l.Speed>>8&0x07)<<4) | breath,
		l.Brightness,
	}
}

func (d *Device) readLighting(ctx context.Context, zones int) (LightingZones, error) {
	if zones <= 0 {
		return LightingZones{}, nil
	}
	first, err := d.requestSimple(ctx, codeLightingRead, []byte{0}, true)
	if err != nil {
		return LightingZones{}, fmt.Errorf("lighting read: %w", err)
	}
	if len(first.Payload) == 0 {
		return LightingZones{}, fmt.Errorf("golinker: empty lighting response")
	}
	total := int(first.Payload[0])
	if total < lightingBlockSize || total > 4*lightingBlockSize || total%lightingBlockSize != 0 {
		return LightingZones{}, fmt.Errorf("golinker: invalid lighting byte count %d", total)
	}
	if total != zones*lightingBlockSize {
		return LightingZones{}, fmt.Errorf("golinker: lighting byte count %d does not match %d zones", total, zones)
	}
	data := append([]byte(nil), first.Payload[1:]...)
	chunk := 1
	for len(data) < total {
		if chunk > 8 {
			return LightingZones{}, fmt.Errorf("golinker: lighting read exceeded chunk limit (%d/%d bytes)", len(data), total)
		}
		part, err := d.requestSimple(ctx, codeLightingRead, []byte{byte(chunk)}, true)
		if err != nil {
			return LightingZones{}, fmt.Errorf("golinker: lighting chunk %d: %w", chunk, err)
		}
		if len(part.Payload) == 0 {
			return LightingZones{}, fmt.Errorf("golinker: empty lighting chunk %d", chunk)
		}
		data = append(data, part.Payload...)
		chunk++
	}
	data = data[:total]
	z := LightingZones{Entries: make([]Lighting, total/lightingBlockSize)}
	for i := range z.Entries {
		z.Entries[i] = lightingFromWire(data[i*lightingBlockSize : (i+1)*lightingBlockSize])
	}
	return z, nil
}

// ReadLightingZones returns a copy of the lighting configuration loaded by Open.
func (d *Device) ReadLightingZones(ctx context.Context) (LightingZones, error) {
	var out LightingZones
	err := d.submit(ctx, func() error {
		out = d.lighting.clone()
		return nil
	})
	return out, err
}

func validateLightingZones(z LightingZones, count int) error {
	if count <= 0 {
		return fmt.Errorf("golinker: controller does not expose lighting zones")
	}
	if len(z.Entries) != count {
		return fmt.Errorf("golinker: lighting has %d zones, device supports %d", len(z.Entries), count)
	}
	for i, l := range z.Entries {
		if l.Speed > lightingMaxSpeed {
			return fmt.Errorf("golinker: light %d speed %d out of range 0..%d", i+1, l.Speed, lightingMaxSpeed)
		}
	}
	return nil
}

// WriteLightingZones writes all detected lighting zones and updates the device
// cache on success.
func (d *Device) WriteLightingZones(ctx context.Context, zones LightingZones) error {
	next := zones.clone()
	return d.submit(ctx, func() error {
		if err := validateLightingZones(next, d.lightingCount); err != nil {
			return err
		}
		payload := make([]byte, 0, 1+lightingBlockSize*len(next.Entries))
		payload = append(payload, byte(lightingBlockSize*len(next.Entries)))
		for _, l := range next.Entries {
			payload = append(payload, l.wire()...)
		}
		chunk := 0
		for len(payload) > 0 {
			n := min(len(payload), lightingChunkSize)
			part := append([]byte(nil), payload[:n]...)
			payload = payload[n:]
			if _, err := d.requestPacked(ctx, opLightingWrite, part, uint8(chunk)); err != nil {
				return fmt.Errorf("golinker: lighting chunk %d: %w", chunk, err)
			}
			chunk++
		}
		d.lighting = next
		return nil
	})
}
