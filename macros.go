package golinker

import (
	"bytes"
	"context"
	"fmt"
	"time"
)

const (
	codeMacroRead      = 0xb5 // 0xB5 x(): payload [chunk, slot]
	opMacroWrite       = 0x35 // m0(): packed, length tag=slot, seq tag=chunk
	macroChunkSize     = 15
	macroWriteGap      = 150 * time.Millisecond
	macroVerifyTimeout = 750 * time.Millisecond
	macroMaxKeys       = 24
	macroTimeUnit      = 5 * time.Millisecond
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
	if len(raw) == 1 && raw[0] == 0 {
		return Macro{Layout: append(MacroLayout(nil), layout...)}, nil
	}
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
	for row := range rows {
		p := raw[3+row*5 : 3+(row+1)*5]
		left, err := stickDirectionFromWire(p[0] & 0x0f)
		if err != nil {
			return Macro{}, err
		}
		right, err := stickDirectionFromWire(p[0] >> 4)
		if err != nil {
			return Macro{}, err
		}
		units := int(p[3]) | int(p[4])<<8
		step := MacroStep{
			Duration:   time.Duration(units) * macroTimeUnit,
			LeftStick:  left,
			RightStick: right,
		}
		for pos, key := range macroButtonKeys(layout) {
			bit := pos + 8
			if bit >= macroMaxKeys {
				break
			}
			if p[bit/8]&(1<<uint(bit%8)) != 0 {
				step.Buttons = append(step.Buttons, key)
			}
		}
		rest := len(step.Buttons) == 0 && left == StickNeutral && right == StickNeutral
		if rest && len(m.Steps) > 0 {
			prev := &m.Steps[len(m.Steps)-1]
			if len(prev.Buttons) > 0 || prev.LeftStick != StickNeutral || prev.RightStick != StickNeutral {
				// A neutral row releases and pauses the event before it.
				prev.Pause += step.Duration
				continue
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
	for i, s := range m.Steps {
		if s.LeftStick > StickUpLeft || s.RightStick > StickUpLeft {
			return fmt.Errorf("golinker: macro step %d has an invalid stick direction", i+1)
		}
		if s.Duration < 20*time.Millisecond {
			return fmt.Errorf("golinker: macro step %d duration must be >=20ms", i+1)
		}
		if s.Duration%macroTimeUnit != 0 {
			return fmt.Errorf("golinker: macro step %d duration must be a multiple of 5ms", i+1)
		}
		if s.Pause < 0 || s.Pause%macroTimeUnit != 0 {
			return fmt.Errorf("golinker: macro step %d pause must be a non-negative multiple of 5ms", i+1)
		}
		units := int(s.Duration / macroTimeUnit)
		if units > 65535 {
			return fmt.Errorf("golinker: macro step %d duration too large", i+1)
		}
		pauseUnits := int(s.Pause / macroTimeUnit)
		if pauseUnits > 65535 {
			return fmt.Errorf("golinker: macro step %d pause too large", i+1)
		}
		for _, key := range s.Buttons {
			if key == KeyL3D || key == KeyR3D || !containsKey(layout, key) {
				return fmt.Errorf("golinker: key 0x%x is not a macro button", uint16(key))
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

// macroButtonKeys returns the layout's button columns in wire order. The first
// two layout entries name the analog sticks; their low-byte nibbles encode
// stick directions and are not button bits. All buttons start at bit 8.
func macroButtonKeys(layout MacroLayout) MacroLayout {
	keys := make(MacroLayout, 0, len(layout))
	for _, key := range layout {
		if key == KeyL3D || key == KeyR3D {
			continue
		}
		keys = append(keys, key)
	}
	return keys
}

// EncodeMacro builds the raw payload expected by opcode 0x35.
func EncodeMacro(m Macro, layout MacroLayout) ([]byte, error) {
	if err := validateMacro(m, layout); err != nil {
		return nil, err
	}
	// The wire format stores a press row followed by a no-button release row.
	// GoPad's logical steps therefore become one or two raw rows.
	rows := make([]MacroStep, 0, len(m.Steps)*2)
	for _, step := range m.Steps {
		rows = append(rows, step)
		active := len(step.Buttons) > 0 || step.LeftStick != StickNeutral || step.RightStick != StickNeutral
		if !active {
			continue
		}
		pause := step.Pause
		if pause <= 0 {
			pause = 20 * time.Millisecond
		}
		rows = append(rows, MacroStep{Duration: pause})
	}
	out := make([]byte, 3+len(rows)*5)
	out[0] = byte(len(rows)*5 + 2)
	loopUnits := int(m.Loop / macroTimeUnit)
	out[1] = byte(loopUnits & 0xff)
	out[2] = m.Flags&0xf0 | byte((loopUnits>>8)&0x0f)
	buttons := macroButtonKeys(layout)
	for row, step := range rows {
		p := out[3+row*5 : 3+(row+1)*5]
		left, err := stickWire(step.LeftStick)
		if err != nil {
			return nil, err
		}
		right, err := stickWire(step.RightStick)
		if err != nil {
			return nil, err
		}
		p[0] = left | right<<4
		for _, key := range step.Buttons {
			for pos, k := range buttons {
				bit := pos + 8
				if k == key && bit < macroMaxKeys {
					p[bit/8] |= 1 << uint(bit%8)
					break
				}
			}
		}
		units := uint16(step.Duration / macroTimeUnit)
		p[3] = byte(units)
		p[4] = byte(units >> 8)
	}
	return out, nil
}

// stickWire maps a direction to its low-nibble wire value.
func stickWire(d StickDirection) (byte, error) {
	switch d {
	case StickNeutral:
		return 8, nil
	case StickUp:
		return 0, nil
	case StickUpRight:
		return 1, nil
	case StickRight:
		return 2, nil
	case StickDownRight:
		return 3, nil
	case StickDown:
		return 4, nil
	case StickDownLeft:
		return 5, nil
	case StickLeft:
		return 6, nil
	case StickUpLeft:
		return 7, nil
	default:
		return 8, fmt.Errorf("golinker: invalid stick direction %d", d)
	}
}

// stickDirectionFromWire reads one direction nibble; 8 is neutral.
func stickDirectionFromWire(v byte) (StickDirection, error) {
	switch v {
	case 0:
		return StickUp, nil
	case 1:
		return StickUpRight, nil
	case 2:
		return StickRight, nil
	case 3:
		return StickDownRight, nil
	case 4:
		return StickDown, nil
	case 5:
		return StickDownLeft, nil
	case 6:
		return StickLeft, nil
	case 7:
		return StickUpLeft, nil
	case 8:
		return StickNeutral, nil
	default:
		return StickNeutral, fmt.Errorf("golinker: invalid stick direction nibble %d", v)
	}
}

// writeMacroGap waits for the controller to commit the previous chunk.
func (d *Device) writeMacroGap(ctx context.Context) error {
	timer := time.NewTimer(macroWriteGap)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-d.done:
		return ErrClosed
	case <-timer.C:
		return nil
	}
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
		n := min(len(payload), macroChunkSize)
		part := append([]byte(nil), payload[:n]...)
		payload = payload[n:]
		if _, err := d.requestPackedTag(ctx, opMacroWrite, part, uint8(slot), uint8(chunk), true); err != nil {
			return fmt.Errorf("golinker: macro chunk %d: %w", chunk, err)
		}
		// The controller needs time to commit one chunk before the next arrives.
		// The final chunk is settled once after the loop.
		if len(payload) > 0 {
			if err := d.writeMacroGap(ctx); err != nil {
				return err
			}
		}
	}
	// Let the controller commit the final chunk before the caller reads back.
	return d.writeMacroGap(ctx)
}

// WriteMacro encodes and stores a host macro. It verifies the write with a
// short best-effort read-back; some controllers stop answering macro-read
// chunks right after a write, which must not turn a successful save into an
// error. A read-back that completes but differs still reports a failure.
func (d *Device) WriteMacro(ctx context.Context, m Macro, layout MacroLayout) error {
	payload, err := EncodeMacro(m, layout)
	if err != nil {
		return err
	}
	if err := d.WriteMacroRaw(ctx, m.Slot, payload); err != nil {
		return err
	}

	// WriteMacroRaw already waited for the final chunk to settle. Keep the
	// read-back short: it is best-effort and must not delay a successful save
	// when the firmware stops answering macro reads.
	verifyCtx, cancel := context.WithTimeout(ctx, macroVerifyTimeout)
	defer cancel()
	raw, err := d.ReadMacroRaw(verifyCtx, m.Slot)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if len(raw) < len(payload) || !bytes.Equal(raw[:len(payload)], payload) {
		return fmt.Errorf("golinker: macro read-back differs after write")
	}
	return nil
}

// DeleteMacro writes an empty macro record to a slot.
func (d *Device) DeleteMacro(ctx context.Context, slot int) error {
	return d.WriteMacroRaw(ctx, slot, []byte{2, 0, 0})
}
