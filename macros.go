package golinker

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"
)

type StickDirection uint8

const (
	StickNeutral StickDirection = iota
	StickUp
	StickUpRight
	StickRight
	StickDownRight
	StickDown
	StickDownLeft
	StickLeft
	StickUpLeft
)

type MacroStep struct {
	Duration   time.Duration
	Pause      time.Duration
	Buttons    []Button
	LeftStick  StickDirection
	RightStick StickDirection
}

type Macro struct {
	Loop   bool
	Repeat time.Duration
	Steps  []MacroStep
}

func (m Macro) clone() Macro {
	out := Macro{Loop: m.Loop, Repeat: m.Repeat}
	if len(m.Steps) > 0 {
		out.Steps = make([]MacroStep, len(m.Steps))
		for i, s := range m.Steps {
			out.Steps[i] = s
			out.Steps[i].Buttons = append([]Button(nil), s.Buttons...)
		}
	}
	return out
}

type MacroSlot struct {
	Button Button
	Macro  Macro
}

type Macros struct {
	Entries []MacroSlot
}

func (m Macros) clone() Macros {
	out := Macros{Entries: make([]MacroSlot, len(m.Entries))}
	for i, e := range m.Entries {
		out.Entries[i] = MacroSlot{Button: e.Button, Macro: e.Macro.clone()}
	}
	return out
}

const (
	codeMacroRead      = 0xb5
	codeMacroLayout    = 0xb0
	macroLayoutKind    = 5
	opMacroWrite       = 0x35
	macroChunkSize     = 15
	macroWriteGap      = 150 * time.Millisecond
	macroVerifyTimeout = 750 * time.Millisecond
	macroMaxKeys       = 24
	macroMaxRows       = 16
	macroTimeUnit      = 5 * time.Millisecond
	emptyMacroSize     = 2
)

var allowedMacroButtons = map[Button]bool{
	ButtonA: true, ButtonB: true, ButtonX: true, ButtonY: true,
	ButtonL1: true, ButtonL2: true, ButtonL3: true,
	ButtonR1: true, ButtonR2: true, ButtonR3: true,
	ButtonUp: true, ButtonDown: true, ButtonLeft: true, ButtonRight: true,
	ButtonPlus: true, ButtonMinus: true,
}

func macroButtonFromCode(code byte) Button {
	switch code {
	case 0x5d:
		return ButtonMinus
	case 0x5e:
		return ButtonPlus
	default:
		return buttonFromCode(code)
	}
}

func macroButtonKeys(layout []Button) []Button {
	out := make([]Button, 0, len(layout))
	for _, b := range layout {
		code, ok := buttonCode(b)
		if ok && (code == 0x12 || code == 0x13) {
			continue
		}
		out = append(out, b)
	}
	return out
}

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

func (d *Device) readMacroLayout(ctx context.Context) ([]Button, error) {
	f, err := d.requestSimple(ctx, codeMacroLayout, []byte{0, macroLayoutKind}, true)
	if err != nil {
		return nil, fmt.Errorf("golinker: read macro layout: %w", err)
	}
	if len(f.Payload) < 2 {
		return nil, fmt.Errorf("golinker: short macro-layout response: %x", f.Payload)
	}
	total := int(f.Payload[0])
	received := len(f.Payload) - 1
	data := append([]byte(nil), f.Payload[2:]...)
	chunk := 1
	for total > received {
		if chunk > 32 {
			return nil, fmt.Errorf("golinker: macro-layout read exceeded chunk limit")
		}
		part, err := d.requestSimple(ctx, codeMacroLayout, []byte{byte(chunk), macroLayoutKind}, true)
		if err != nil {
			return nil, fmt.Errorf("golinker: macro-layout chunk %d: %w", chunk, err)
		}
		if len(part.Payload) == 0 {
			break
		}
		received += len(part.Payload)
		if len(part.Payload) > 1 {
			data = append(data, part.Payload[1:]...)
		}
		chunk++
	}
	layout := make([]Button, 0, len(data))
	for _, v := range data {
		if v&0x80 == 0 {
			layout = append(layout, macroButtonFromCode(v))
			continue
		}
		n := int(v&0x7f) - 1
		if len(layout) == 0 || n < 0 {
			return nil, fmt.Errorf("golinker: invalid macro-layout RLE byte 0x%02x", v)
		}
		lastCode, ok := buttonCode(layout[len(layout)-1])
		if !ok {
			return nil, fmt.Errorf("golinker: invalid macro-layout key %q", layout[len(layout)-1])
		}
		last := int(lastCode)
		for range n {
			last++
			layout = append(layout, macroButtonFromCode(byte(last)))
		}
	}
	if len(layout) == 0 {
		return nil, fmt.Errorf("golinker: empty macro layout")
	}
	if len(layout) > macroMaxKeys {
		return nil, fmt.Errorf("golinker: macro layout has %d columns, max %d", len(layout), macroMaxKeys)
	}
	return layout, nil
}

func macroSlotLabel(slot int) Button {
	switch slot {
	case 0:
		return ButtonA
	case 1:
		return ButtonB
	case 2:
		return ButtonX
	case 3:
		return ButtonY
	default:
		return ""
	}
}

func (d *Device) readMacroRaw(ctx context.Context, slot int) ([]byte, error) {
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
	chunk := 1
	for len(data) < total+1 {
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
		chunk++
	}
	return data, nil
}

func parseMacroRaw(raw []byte, layout []Button) (Macro, error) {
	if len(raw) == 1 && raw[0] == 0 {
		return Macro{}, nil
	}
	if len(raw) < 3 {
		return Macro{}, fmt.Errorf("golinker: macro record too short: %d", len(raw))
	}
	total := int(raw[0])
	if total < 2 || (total-2)%5 != 0 {
		return Macro{}, fmt.Errorf("golinker: invalid macro size %d", total)
	}
	rows := (total - 2) / 5
	if rows > macroMaxRows {
		return Macro{}, fmt.Errorf("golinker: macro has too many steps: %d", rows)
	}
	need := 3 + rows*5
	if len(raw) < need {
		return Macro{}, fmt.Errorf("golinker: short macro record: got %d, need %d", len(raw), need)
	}
	loopUnits := int(raw[1]) | int(raw[2]&0x0f)<<8
	m := Macro{
		Loop:   loopUnits > 0,
		Repeat: time.Duration(loopUnits) * macroTimeUnit,
	}
	buttons := macroButtonKeys(layout)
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
		for pos, key := range buttons {
			bit := pos + 8
			if bit >= macroMaxKeys {
				break
			}
			if p[bit/8]&(1<<uint(bit%8)) != 0 && allowedMacroButtons[key] {
				step.Buttons = append(step.Buttons, key)
			}
		}
		rest := len(step.Buttons) == 0 && left == StickNeutral && right == StickNeutral
		if rest {
			if len(m.Steps) > 0 {
				m.Steps[len(m.Steps)-1].Pause += step.Duration
			}
			continue
		}
		m.Steps = append(m.Steps, step)
	}
	return m, nil
}

func validateMacroStep(step MacroStep, layout []Button, index int) error {
	if step.Duration < 20*time.Millisecond {
		return fmt.Errorf("golinker: macro step %d duration must be >=20ms", index+1)
	}
	if step.Duration%macroTimeUnit != 0 {
		return fmt.Errorf("golinker: macro step %d duration must be a multiple of 5ms", index+1)
	}
	if units := int(step.Duration / macroTimeUnit); units > 65535 {
		return fmt.Errorf("golinker: macro step %d duration too large", index+1)
	}
	if step.Pause != 0 {
		if step.Pause < 20*time.Millisecond {
			return fmt.Errorf("golinker: macro step %d pause must be >=20ms", index+1)
		}
		if step.Pause%macroTimeUnit != 0 {
			return fmt.Errorf("golinker: macro step %d pause must be a multiple of 5ms", index+1)
		}
		if units := int(step.Pause / macroTimeUnit); units > 65535 {
			return fmt.Errorf("golinker: macro step %d pause too large", index+1)
		}
	}
	if step.LeftStick > StickUpLeft {
		return fmt.Errorf("golinker: macro step %d has invalid left stick direction", index+1)
	}
	if step.RightStick > StickUpLeft {
		return fmt.Errorf("golinker: macro step %d has invalid right stick direction", index+1)
	}
	buttons := macroButtonKeys(layout)
	seen := make(map[Button]bool, len(step.Buttons))
	vertical, horizontal := 0, 0
	for _, b := range step.Buttons {
		if !allowedMacroButtons[b] {
			return fmt.Errorf("golinker: macro step %d button %q is not accepted", index+1, b)
		}
		if seen[b] {
			return fmt.Errorf("golinker: macro step %d repeats button %q", index+1, b)
		}
		seen[b] = true
		switch b {
		case ButtonUp, ButtonDown:
			vertical++
		case ButtonLeft, ButtonRight:
			horizontal++
		}
		found := slices.Contains(buttons, b)
		if !found {
			return fmt.Errorf("golinker: macro step %d button %q is not in device layout", index+1, b)
		}
	}
	if vertical > 1 || horizontal > 1 {
		return fmt.Errorf("golinker: macro step %d has invalid d-pad combination", index+1)
	}
	return nil
}

func macroStepActive(s MacroStep) bool {
	return len(s.Buttons) > 0 || s.LeftStick != StickNeutral || s.RightStick != StickNeutral
}

func encodeMacro(m Macro, layout []Button, flags byte) ([]byte, error) {
	if m.Loop {
		if m.Repeat <= 0 {
			return nil, fmt.Errorf("golinker: looping macro requires positive repeat interval")
		}
		if m.Repeat%macroTimeUnit != 0 {
			return nil, fmt.Errorf("golinker: macro repeat must be a multiple of 5ms")
		}
		if units := int(m.Repeat / macroTimeUnit); units > 4095 {
			return nil, fmt.Errorf("golinker: macro repeat too large")
		}
	} else if m.Repeat != 0 {
		return nil, fmt.Errorf("golinker: non-looping macro cannot have repeat interval")
	}
	active := make([]MacroStep, 0, len(m.Steps))
	for _, s := range m.Steps {
		if macroStepActive(s) {
			active = append(active, s)
		}
	}
	if len(active) == 0 {
		return nil, fmt.Errorf("golinker: macro has no active steps")
	}
	for i, s := range active {
		if err := validateMacroStep(s, layout, i); err != nil {
			return nil, err
		}
	}
	if len(active)*2 > macroMaxRows {
		return nil, fmt.Errorf("golinker: macro has too many rows: %d", len(active)*2)
	}
	rows := len(active) * 2
	out := make([]byte, 3+rows*5)
	out[0] = byte(rows*5 + emptyMacroSize)
	var loopUnits int
	if m.Loop {
		loopUnits = int(m.Repeat / macroTimeUnit)
	}
	out[1] = byte(loopUnits & 0xff)
	out[2] = flags&0xf0 | byte((loopUnits>>8)&0x0f)
	buttonKeys := macroButtonKeys(layout)
	writeRow := func(row int, step MacroStep, pause time.Duration) error {
		p := out[3+row*5 : 3+(row+1)*5]
		left, err := stickWire(step.LeftStick)
		if err != nil {
			return err
		}
		right, err := stickWire(step.RightStick)
		if err != nil {
			return err
		}
		p[0] = left | right<<4
		for _, key := range step.Buttons {
			for pos, k := range buttonKeys {
				bit := pos + 8
				if k == key && bit < macroMaxKeys {
					p[bit/8] |= 1 << uint(bit%8)
					break
				}
			}
		}
		units := uint16(pause / macroTimeUnit)
		p[3] = byte(units)
		p[4] = byte(units >> 8)
		return nil
	}
	for i, s := range active {
		if err := writeRow(i*2, s, s.Duration); err != nil {
			return nil, err
		}
		pause := s.Pause
		if pause == 0 {
			pause = 20 * time.Millisecond
		}
		release := MacroStep{LeftStick: StickNeutral, RightStick: StickNeutral}
		if err := writeRow(i*2+1, release, pause); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (d *Device) sleepCtx(ctx context.Context, dur time.Duration) error {
	timer := time.NewTimer(dur)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-d.closed:
		return ErrClosed
	case <-timer.C:
		return nil
	}
}

func (d *Device) writeMacroRaw(ctx context.Context, slot int, payload []byte) error {
	if slot < 0 || slot > 7 {
		return fmt.Errorf("golinker: macro slot must be 0..7")
	}
	if len(payload) == 0 {
		return fmt.Errorf("golinker: empty macro payload")
	}
	chunk := 0
	for len(payload) > 0 {
		n := min(len(payload), macroChunkSize)
		part := append([]byte(nil), payload[:n]...)
		payload = payload[n:]
		if _, err := d.requestPackedTag(ctx, opMacroWrite, part, uint8(slot), uint8(chunk), true); err != nil {
			return fmt.Errorf("golinker: macro chunk %d: %w", chunk, err)
		}
		if len(payload) > 0 {
			if err := d.sleepCtx(ctx, macroWriteGap); err != nil {
				return err
			}
		}
		chunk++
	}
	return d.sleepCtx(ctx, macroWriteGap)
}

// readMacros reads layout, active slots and current macro records.
func (d *Device) readMacros(ctx context.Context, caps *Capabilities) ([]Button, []int, Macros, map[int][]byte, error) {
	layout, err := d.readMacroLayout(ctx)
	if err != nil {
		return nil, nil, Macros{}, nil, err
	}
	slots := make([]int, 0, 8)
	if caps != nil {
		for i, on := range caps.Macros {
			if on {
				slots = append(slots, i)
			}
		}
	}
	macros := Macros{Entries: make([]MacroSlot, len(slots))}
	raws := make(map[int][]byte, len(slots))
	for i, slot := range slots {
		raw, err := d.readMacroRaw(ctx, slot)
		if err != nil {
			return nil, nil, Macros{}, nil, fmt.Errorf("golinker: read macro slot %d: %w", slot, err)
		}
		m, err := parseMacroRaw(raw, layout)
		if err != nil {
			return nil, nil, Macros{}, nil, fmt.Errorf("golinker: parse macro slot %d: %w", slot, err)
		}
		macros.Entries[i] = MacroSlot{Button: macroSlotLabel(slot), Macro: m}
		raws[slot] = append([]byte(nil), raw...)
	}
	return layout, slots, macros, raws, nil
}

// ReadMacros returns a copy of the macro configuration loaded by Open.
func (d *Device) ReadMacros(ctx context.Context) (Macros, error) {
	var out Macros
	err := d.submit(ctx, func() error {
		out = d.macros.clone()
		return nil
	})
	return out, err
}

func macroFlags(raw []byte) byte {
	if len(raw) >= 3 {
		return raw[2] & 0xf0
	}
	return 0
}

// WriteMacro writes a macro to the slot associated with A, B, X or Y.
func (d *Device) WriteMacro(ctx context.Context, button Button, macro Macro) error {
	next := macro.clone()
	return d.submit(ctx, func() error {
		idx := -1
		slot := -1
		for i, e := range d.macros.Entries {
			if e.Button == button {
				idx = i
				slot = d.macroSlots[i]
				break
			}
		}
		if idx < 0 || slot < 0 {
			return fmt.Errorf("golinker: macro button %q is not available", button)
		}
		payload, err := encodeMacro(next, d.macroLayout, macroFlags(d.macroRaw[slot]))
		if err != nil {
			return err
		}
		if err := d.writeMacroRaw(ctx, slot, payload); err != nil {
			return fmt.Errorf("golinker: write macro %q: %w", button, err)
		}
		verifyCtx, cancel := context.WithTimeout(ctx, macroVerifyTimeout)
		defer cancel()
		readBack, readErr := d.readMacroRaw(verifyCtx, slot)
		if readErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
		} else if len(readBack) < len(payload) || !bytes.Equal(readBack[:len(payload)], payload) {
			return fmt.Errorf("golinker: macro read-back differs after write")
		}
		parsed, err := parseMacroRaw(payload, d.macroLayout)
		if err != nil {
			return err
		}
		d.macros.Entries[idx].Macro = parsed
		d.macroRaw[slot] = append([]byte(nil), payload...)
		return nil
	})
}

// ResetMacros clears every macro slot reported by the firmware.
// ResetMacros restores the four A/B/X/Y macro slots to emit their matching
// button and clears any extra macro slots.
func (d *Device) ResetMacros(ctx context.Context) error {
	return d.submit(ctx, func() error {
		empty := []byte{emptyMacroSize, 0, 0}
		for i, slot := range d.macroSlots {
			button := d.macros.Entries[i].Button
			switch button {
			case ButtonA, ButtonB, ButtonX, ButtonY:
			default:
				if err := d.writeMacroRaw(ctx, slot, empty); err != nil {
					return fmt.Errorf("golinker: clear macro slot %d: %w", slot, err)
				}
				d.macros.Entries[i].Macro = Macro{}
				d.macroRaw[slot] = append([]byte(nil), empty...)
				continue
			}
			resetMacro := Macro{
				Steps: []MacroStep{{
					Duration: 100 * time.Millisecond,
					Pause:    20 * time.Millisecond,
					Buttons:  []Button{button},
				}},
			}
			payload, err := encodeMacro(resetMacro, d.macroLayout, macroFlags(d.macroRaw[slot]))
			if err != nil {
				return fmt.Errorf("golinker: encode default macro %q: %w", button, err)
			}
			if err := d.writeMacroRaw(ctx, slot, payload); err != nil {
				return fmt.Errorf("golinker: reset macro slot %d: %w", slot, err)
			}
			d.macros.Entries[i].Macro = resetMacro
			d.macroRaw[slot] = append([]byte(nil), payload...)
		}
		return nil
	})
}
