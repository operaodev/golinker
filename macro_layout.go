package golinker

import (
	"context"
	"fmt"
)

const (
	codeMacroLayout = 0xb0 // 0xB0 with [0,5], decoded by y1.c.a0()
	macroLayoutKind = 5
)

// ReadMacroLayout reads the controller's ordered macro key-column table.
//
// The firmware sends a run-length encoded list: a byte with bit 7 clear is a
// key code; a byte with bit 7 set repeats "previous key + 1" that many times.
// This is the same decoding used by HostActivity.a0(int[]).
func (d *Device) ReadMacroLayout(ctx context.Context) (MacroLayout, error) {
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
	for chunk := 1; total > received; chunk++ {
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
		data = append(data, part.Payload[1:]...)
	}
	layout := make(MacroLayout, 0, len(data))
	for _, v := range data {
		if v&0x80 == 0 {
			layout = append(layout, KeyCode(v))
			continue
		}
		n := int(v&0x7f) - 1
		if len(layout) == 0 || n < 0 {
			return nil, fmt.Errorf("golinker: invalid macro-layout RLE byte 0x%02x", v)
		}
		last := layout[len(layout)-1]
		for i := 0; i < n; i++ {
			last++
			layout = append(layout, last)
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
