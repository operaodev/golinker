package golinker

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"
)

const (
	codeMacroRead  = 0xb5 // 0xB5 x(): payload [chunk, slot]
	opMacroWrite   = 0x35 // m0(): packed, length tag=slot, seq tag=chunk
	macroChunkSize = 15
	macroMaxKeys   = 24
	macroTimeUnit  = 5 * time.Millisecond
)

// ReadMacroRaw reads the raw on-device macro record for slot 0..7. The first
// byte of the returned record is the payload size used by the firmware.
func (d *Device) ReadMacroRaw(ctx context.Context, slot int) ([]byte, error) {
	if slot < 0 || slot > 7 {
		return nil, fmt.Errorf("golinker: macro slot must be 0..7")
	}
	f, err := d.requestSimple(ctx, codeMacroRead, []byte{0, byte(slot)}, true)
	if err != nil {
		return nil, err
	}
	if len(f.Payload) == 0 {
		return nil, fmt.Errorf("golinker: empty macro response")
	}
	total := int(f.Payload[0])
	data := append([]byte(nil), f.Payload...)
	for chunk := 1; len(data) < total+1; chunk++ {
		if chunk > 16 {
			return nil, fmt.Errorf("golinker: macro read exceeded chunk limit (%d/%d bytes)", len(data), total+1)
		}
		part, err := d.requestSimple(ctx, codeMacroRead, []byte{byte(chunk), byte(slot)}, true)
		if err != nil {
			return nil, fmt.Errorf("golinker: macro chunk %d: %w", chunk, err)
		}
		if len(part.Payload) == 0 {
			break
		}
		data = append(data, part.Payload...)
	}
	return data, nil
}

// ParseMacro decodes a raw host macro. layout describes the controller's macro
// key-column order. When layout is nil only timings and raw bits are returned.
func ParseMacro(raw []byte, layout MacroLayout) (Macro, error) {
	if len(raw) < 3 {
		return Macro{}, fmt.Errorf("golinker: macro record too short: %d", len(raw))
	}
	total := int(raw[0])
	if total < 2 || (total-2)%5 != 0 {
		return Macro{}, fmt.Errorf("golinker: invalid macro size %d", total)
	}
	rows := (total - 2) / 5
	if rows > 16 {
		return Macro{}, fmt.Errorf("golinker: macro has too many steps: %d", rows)
	}
	need := 3 + rows*5
	if len(raw) < need {
		return Macro{}, fmt.Errorf("golinker: short macro record: got %d, need %d", len(raw), need)
	}
	loopUnits := int(raw[1]) | (int(raw[2]&0x0f) << 8)
	m := Macro{
		Loop:   time.Duration(loopUnits) * macroTimeUnit,
		Flags:  raw[2] & 0xf0,
		Raw:    append([]byte(nil), raw[:need]...),
		Layout: append(MacroLayout(nil), layout...),
	}
	for row := 0; row < rows; row++ {
		p := raw[3+row*5 : 3+(row+1)*5]
		units := int(p[3])<<8 | int(p[4])
		step := MacroStep{Duration: time.Duration(units) * macroTimeUnit}
		for i, key := range layout {
			if i >= macroMaxKeys {
				break
			}
			if p[i/8]&(1<<uint(i%8)) != 0 {
				step.Buttons = append(step.Buttons, key)
			}
		}
		m.Steps = append(m.Steps, step)
	}
	return m, nil
}

// ReadMacro reads and decodes a host macro. Use ReadMacroRaw when the
// controller's key-column layout is not known.
func (d *Device) ReadMacro(ctx context.Context, slot int, layout MacroLayout) (Macro, error) {
	raw, err := d.ReadMacroRaw(ctx, slot)
	if err != nil {
		return Macro{}, err
	}
	m, err := ParseMacro(raw, layout)
	if err != nil {
		return Macro{}, err
	}
	m.Slot = slot
	return m, nil
}

func validateMacro(m Macro, layout MacroLayout) error {
	if m.Slot < 0 || m.Slot > 7 {
		return fmt.Errorf("golinker: macro slot must be 0..7")
	}
	if len(layout) > macroMaxKeys {
		return fmt.Errorf("golinker: macro layout has %d keys, maximum is %d", len(layout), macroMaxKeys)
	}
	if len(m.Steps) == 0 || len(m.Steps) > 16 {
		return fmt.Errorf("golinker: macro must have 1..16 steps, got %d", len(m.Steps))
	}
	if m.Loop < 0 || m.Loop > 1275*macroTimeUnit {
		return fmt.Errorf("golinker: macro loop must be 0..6375ms")
	}
	for i, s := range m.Steps {
		if s.Duration < 20*time.Millisecond {
			return fmt.Errorf("golinker: macro step %d duration must be >=20ms", i+1)
		}
		if s.Duration%macroTimeUnit != 0 {
			return fmt.Errorf("golinker: macro step %d duration must be a multiple of 5ms", i+1)
		}
		units := int(s.Duration / macroTimeUnit)
		if units > 65535 {
			return fmt.Errorf("golinker: macro step %d duration too large", i+1)
		}
		for _, key := range s.Buttons {
			if !containsKey(layout, key) {
				return fmt.Errorf("golinker: key 0x%x is not in macro layout", uint16(key))
			}
		}
	}
	return nil
}

func containsKey(layout MacroLayout, key KeyCode) bool {
	for _, k := range layout {
		if k == key {
			return true
		}
	}
	return false
}

// EncodeMacro builds the raw payload expected by opcode 0x35.
func EncodeMacro(m Macro, layout MacroLayout) ([]byte, error) {
	if err := validateMacro(m, layout); err != nil {
		return nil, err
	}
	if len(m.Steps) < 5 {
		// The official app always presents at least five rows and the firmware
		// accepts that padding. Pad with zero-duration/no-button rows.
		for len(m.Steps) < 5 {
			m.Steps = append(m.Steps, MacroStep{Duration: 20 * time.Millisecond})
		}
	}
	rows := len(m.Steps)
	out := make([]byte, 3+rows*5)
	out[0] = byte(rows*5 + 2)
	loopUnits := int(m.Loop / macroTimeUnit)
	out[1] = byte(loopUnits & 0xff)
	out[2] = m.Flags&0xf0 | byte((loopUnits>>8)&0x0f)
	for row, step := range m.Steps {
		p := out[3+row*5 : 3+(row+1)*5]
		for _, key := range step.Buttons {
			for i, k := range layout {
				if k == key && i < macroMaxKeys {
					p[i/8] |= 1 << uint(i%8)
					break
				}
			}
		}
		binary.BigEndian.PutUint16(p[3:5], uint16(step.Duration/macroTimeUnit))
	}
	return out, nil
}

// WriteMacroRaw sends an already encoded payload. Chunks use sequence tag =
// chunk index and length tag = slot, matching the app's m0() calls.
func (d *Device) WriteMacroRaw(ctx context.Context, slot int, payload []byte) error {
	if slot < 0 || slot > 7 {
		return fmt.Errorf("golinker: macro slot must be 0..7")
	}
	if len(payload) == 0 {
		return fmt.Errorf("golinker: empty macro payload")
	}
	for chunk := 0; len(payload) > 0; chunk++ {
		n := len(payload)
		if n > macroChunkSize {
			n = macroChunkSize
		}
		part := append([]byte(nil), payload[:n]...)
		payload = payload[n:]
		if _, err := d.requestPackedTag(ctx, opMacroWrite, part, uint8(slot), uint8(chunk), true); err != nil {
			return fmt.Errorf("golinker: macro chunk %d: %w", chunk, err)
		}
	}
	return nil
}

// WriteMacro encodes and stores a host macro.
func (d *Device) WriteMacro(ctx context.Context, m Macro, layout MacroLayout) error {
	payload, err := EncodeMacro(m, layout)
	if err != nil {
		return err
	}
	return d.WriteMacroRaw(ctx, m.Slot, payload)
}

// DeleteMacro writes an empty macro record to a slot.
func (d *Device) DeleteMacro(ctx context.Context, slot int) error {
	return d.WriteMacroRaw(ctx, slot, []byte{2, 0, 0})
}
