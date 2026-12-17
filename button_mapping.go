package golinker

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

type Button string

type ButtonMappingEntry struct {
	Input  Button
	Output Button
}

// ButtonMapping keeps the physical button order because the controller
// protocol is positional.
type ButtonMapping struct {
	Entries []ButtonMappingEntry
}

const (
	ButtonA Button = "A"
	ButtonB Button = "B"
	ButtonX Button = "X"
	ButtonY Button = "Y"

	ButtonUp    Button = "Up"
	ButtonDown  Button = "Down"
	ButtonLeft  Button = "Left"
	ButtonRight Button = "Right"

	ButtonL1 Button = "L1"
	ButtonL2 Button = "L2"
	ButtonL3 Button = "L3"
	ButtonR1 Button = "R1"
	ButtonR2 Button = "R2"
	ButtonR3 Button = "R3"

	ButtonPlus  Button = "Plus"
	ButtonMinus Button = "Minus"

	// Códigos del protocolo no usados para el remapeo de juego (se conservan
	// para no perder el vocabulario original):
	// ButtonHome   Button = "Home"
	// ButtonL3D    Button = "L3D"    // dirección del stick izquierdo (macro)
	// ButtonR3D    Button = "R3D"    // dirección del stick derecho (macro)
	// ButtonL4     Button = "L4"
	// ButtonR4     Button = "R4"
	// ButtonL5     Button = "L5"
	// ButtonR5     Button = "R5"
	// ButtonML     Button = "ML"     // botón de macro izquierdo
	// ButtonMR     Button = "MR"     // botón de macro derecho
	// ButtonSensor Button = "Sensor" // tecla virtual de sensor/giroscopio
)

const rawButtonPrefix = "Key0x"

var buttonCodes = map[Button]byte{
	ButtonA:     0x01,
	ButtonB:     0x02,
	ButtonX:     0x03,
	ButtonY:     0x04,
	ButtonL1:    0x05,
	ButtonR1:    0x06,
	ButtonL2:    0x07,
	ButtonR2:    0x08,
	ButtonMinus: 0x09,
	ButtonPlus:  0x0a,
	ButtonL3:    0x0b,
	ButtonR3:    0x0c,
	ButtonDown:  0x0d,
	ButtonUp:    0x0e,
	ButtonRight: 0x0f,
	ButtonLeft:  0x10,
	// ButtonHome:   0x11,
	// ButtonL3D:    0x12,
	// ButtonR3D:    0x13,
	// ButtonL4:     0x14,
	// ButtonR4:     0x15,
	// ButtonL5:     0x16,
	// ButtonR5:     0x17,
	// ButtonML:     0x18,
	// ButtonMR:     0x19,
	// ButtonSensor: 0xdc,
}

var codeButtons = func() map[byte]Button {
	out := make(map[byte]Button, len(buttonCodes))
	for b, code := range buttonCodes {
		out[code] = b
	}
	return out
}()

func buttonCode(b Button) (byte, bool) {
	if code, ok := buttonCodes[b]; ok {
		return code, true
	}
	s := string(b)
	if !strings.HasPrefix(s, rawButtonPrefix) || len(s) != len(rawButtonPrefix)+2 {
		return 0, false
	}
	v, err := strconv.ParseUint(s[len(rawButtonPrefix):], 16, 8)
	if err != nil {
		return 0, false
	}
	return byte(v), true
}

func buttonFromCode(code byte) Button {
	if b, ok := codeButtons[code]; ok {
		return b
	}
	return Button(fmt.Sprintf("%s%02X", rawButtonPrefix, code))
}

// Output returns the mapped output for a physical button.
func (m ButtonMapping) Output(input Button) (Button, bool) {
	for _, e := range m.Entries {
		if e.Input == input {
			return e.Output, true
		}
	}
	return "", false
}

// Changed returns only the buttons whose output differs from their input.
func (m ButtonMapping) Changed() []ButtonMappingEntry {
	var out []ButtonMappingEntry
	for _, e := range m.Entries {
		if e.Input != e.Output {
			out = append(out, e)
		}
	}
	return out
}

// WithOutput returns a copy with input mapped to output.
func (m ButtonMapping) WithOutput(input, output Button) (ButtonMapping, error) {
	next := m.clone()
	for i := range next.Entries {
		if next.Entries[i].Input == input {
			next.Entries[i].Output = output
			return next, nil
		}
	}
	return ButtonMapping{}, fmt.Errorf("golinker: button %q not in mapping", input)
}

func (m ButtonMapping) clone() ButtonMapping {
	return ButtonMapping{Entries: append([]ButtonMappingEntry(nil), m.Entries...)}
}

// ReadButtonMapping returns a copy of the mapping loaded by Open.
func (d *Device) ReadButtonMapping(ctx context.Context) (ButtonMapping, error) {
	var out ButtonMapping
	err := d.submit(ctx, func() error {
		out = d.mapping.clone()
		return nil
	})
	return out, err
}

const (
	codePhysicalKeysRead = 0xb0
	codeMappingsRead     = 0xb6
	opMappingsWrite      = 0x36
	mappingChunkSize     = 15
)

func decodeKeyRLE(data []byte) ([]byte, error) {
	keys := make([]byte, 0, len(data))
	for _, v := range data {
		if v&0x80 == 0 {
			keys = append(keys, v)
			continue
		}
		n := int(v&0x7f) - 1
		if len(keys) == 0 || n < 0 {
			return nil, fmt.Errorf("golinker: invalid key RLE byte 0x%02x", v)
		}
		last := keys[len(keys)-1]
		for range n {
			last++
			keys = append(keys, last)
		}
	}
	return keys, nil
}

func (d *Device) readPhysicalKeys(ctx context.Context) ([]byte, error) {
	f, err := d.requestSimple(ctx, codePhysicalKeysRead, []byte{0, 3}, true)
	if err != nil {
		return nil, err
	}
	if len(f.Payload) < 2 {
		return nil, fmt.Errorf("golinker: short physical-key response: %x", f.Payload)
	}
	total := int(f.Payload[0])
	data := append([]byte(nil), f.Payload[2:]...)
	chunk := 1
	for 1+len(data) < total {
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
		chunk++
	}
	return decodeKeyRLE(data)
}

func (d *Device) readMappings(ctx context.Context, physical []byte) ([]byte, error) {
	f, err := d.requestSimple(ctx, codeMappingsRead, []byte{0}, true)
	if err != nil {
		return nil, err
	}
	if len(f.Payload) == 0 {
		return nil, fmt.Errorf("golinker: empty mapping response")
	}
	total := int(f.Payload[0])
	if total == 0 && len(f.Payload) == 1 {
		return append([]byte(nil), physical...), nil
	}
	data := append([]byte(nil), f.Payload[1:]...)
	chunk := 1
	for len(data) < total {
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
		chunk++
	}
	out := make([]byte, len(physical))
	for i := range out {
		if i < len(data) && data[i] != 0 {
			out[i] = data[i]
		} else {
			out[i] = physical[i]
		}
	}
	return out, nil
}

// readButtonMapping reads the physical layout and current outputs from the
// controller. Must run from the worker.
func (d *Device) readButtonMapping(ctx context.Context) (ButtonMapping, error) {
	physical, err := d.readPhysicalKeys(ctx)
	if err != nil {
		return ButtonMapping{}, fmt.Errorf("physical keys: %w", err)
	}
	outputs, err := d.readMappings(ctx, physical)
	if err != nil {
		return ButtonMapping{}, fmt.Errorf("mappings: %w", err)
	}
	m := ButtonMapping{Entries: make([]ButtonMappingEntry, len(physical))}
	for i := range physical {
		m.Entries[i] = ButtonMappingEntry{
			Input:  buttonFromCode(physical[i]),
			Output: buttonFromCode(outputs[i]),
		}
	}
	return m, nil
}

func (d *Device) writeButtonMapping(ctx context.Context, mapping ButtonMapping) error {
	if len(mapping.Entries) == 0 {
		return fmt.Errorf("golinker: empty button mapping")
	}
	if len(mapping.Entries) != len(d.mapping.Entries) {
		return fmt.Errorf("golinker: mapping has %d entries, device layout has %d", len(mapping.Entries), len(d.mapping.Entries))
	}
	if len(mapping.Entries) > 255 {
		return fmt.Errorf("golinker: too many button mappings")
	}
	payload := make([]byte, 0, len(mapping.Entries)+1)
	payload = append(payload, byte(len(mapping.Entries)))
	for i, e := range mapping.Entries {
		physCode, ok := buttonCode(d.mapping.Entries[i].Input)
		if !ok {
			return fmt.Errorf("golinker: invalid physical button %q", d.mapping.Entries[i].Input)
		}
		inCode, ok := buttonCode(e.Input)
		if !ok {
			return fmt.Errorf("golinker: invalid input button %q", e.Input)
		}
		if inCode != physCode {
			return fmt.Errorf("golinker: mapping position %d is %q, want physical %q", i, e.Input, d.mapping.Entries[i].Input)
		}
		outCode, ok := buttonCode(e.Output)
		if !ok {
			return fmt.Errorf("golinker: invalid output button %q", e.Output)
		}
		if outCode == inCode {
			payload = append(payload, 0)
		} else {
			payload = append(payload, outCode)
		}
	}
	chunk := 0
	for len(payload) > 0 {
		n := min(len(payload), mappingChunkSize)
		part := append([]byte(nil), payload[:n]...)
		payload = payload[n:]
		if _, err := d.requestPacked(ctx, opMappingsWrite, part, uint8(chunk)); err != nil {
			return fmt.Errorf("mapping chunk %d: %w", chunk, err)
		}
		chunk++
	}
	return nil
}

// WriteButtonMapping writes a full ordered mapping to the controller and
// updates the device cache on success.
func (d *Device) WriteButtonMapping(ctx context.Context, mapping ButtonMapping) error {
	next := mapping.clone()
	return d.submit(ctx, func() error {
		if err := d.writeButtonMapping(ctx, next); err != nil {
			return err
		}
		d.mapping = next
		return nil
	})
}

// ResetButtonMapping writes an identity mapping using the physical layout
// loaded by Open and updates the device cache on success.
func (d *Device) ResetButtonMapping(ctx context.Context) error {
	return d.submit(ctx, func() error {
		identity := d.mapping.clone()
		for i := range identity.Entries {
			identity.Entries[i].Output = identity.Entries[i].Input
		}
		if err := d.writeButtonMapping(ctx, identity); err != nil {
			return err
		}
		d.mapping = identity
		return nil
	})
}
