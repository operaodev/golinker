package golinker

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/operaodev/golinker/internal/protocol"
)

type fakeTransport struct {
	mu     sync.Mutex
	out    chan []byte
	notify chan []byte
	handle func(protocol.Frame)
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{out: make(chan []byte, 64), notify: make(chan []byte, 64)}
}

func (f *fakeTransport) Write(ctx context.Context, wire []byte) error {
	frame, err := protocol.Decode(wire)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.out <- wire
	f.mu.Unlock()
	if f.handle != nil {
		go f.handle(frame)
	}
	return nil
}

func (f *fakeTransport) Notifications() <-chan []byte { return f.notify }

func (f *fakeTransport) reply(opcode, seq byte, payload []byte) {
	body := []byte{opcode, byte(len(payload) + 5), seq, 0x42}
	body = append(body, payload...)
	body = append(body, protocol.Checksum(body))
	f.notify <- protocol.Encrypt(body)
}

func newTestDevice(t *testing.T, handle func(protocol.Frame)) (*Device, *fakeTransport) {
	t.Helper()
	ft := newFakeTransport()
	ft.handle = handle
	d, err := New(ft, WithTimeout(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, ft
}

func TestInfoAndCapabilities(t *testing.T) {
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		switch f.Opcode {
		case opHandshake:
			ft.reply(opWrapper, f.Seq, []byte{2, 0xdf, 0xaa})
		case opInfo:
			ft.reply(opInfo, f.Seq, []byte{0, 0x10, 0x06, 0x20, 0x13, 0x01, 0x13, 0x52})
		case opFeatures:
			ft.reply(opFeatures, f.Seq, []byte{0, 3, 3, 0x0f, 1, 0x0f, 1, 1, 1, 0x7f, 1})
		}
	}
	ctx := context.Background()
	if err := d.Handshake(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := d.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.VID != "1006" || info.PID != "2013" || !info.Sensor {
		t.Fatalf("info = %+v", info)
	}
	caps, err := d.Capabilities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !caps.Sensor || caps.MacroSlots != 4 || caps.LightZones != 1 || caps.MotorCount != 4 {
		t.Fatalf("caps = %+v", caps)
	}
}

func TestReadLightsChunks(t *testing.T) {
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		if f.Opcode != codeLightingRead {
			return
		}
		if bytes.Equal(f.Payload, []byte{0}) {
			ft.reply(codeLightingRead, f.Seq, []byte{12, 1, 2, 3, 0x04, 0x83, 200, 4, 5, 6, 7, 0x80, 150})
		} else {
			ft.reply(codeLightingRead, f.Seq, []byte{8, 9, 10, 0, 0, 99})
		}
	}
	lights, err := d.ReadLights(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(lights) != 2 || lights[0].R != 1 || lights[1].Zone != 2 || lights[1].B != 6 {
		t.Fatalf("lights = %+v", lights)
	}
}

func TestLightSpeedEncoding(t *testing.T) {
	l := Light{Data5: 0x80, Breathing: true}
	l.SetSpeed(2047)
	if l.Data4 != 0xff || l.Data5 != 0xf0 {
		t.Fatalf("speed 2047 encoded as %02x/%02x, want ff/f0", l.Data4, l.Data5)
	}
	back := lightFromWire(1, []byte{1, 2, 3, l.Data4, l.Data5, 200})
	if back.Speed != 2047 || !back.Breathing {
		t.Fatalf("decoded speed=%d breathing=%v", back.Speed, back.Breathing)
	}
	l.SetBreathing(false)
	if l.Data5 != 0x70 {
		t.Fatalf("breathing off encoded as %02x, want 70", l.Data5)
	}
}

func TestWriteLightsControl(t *testing.T) {
	var wrote protocol.Frame
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		if f.Opcode == opLightingWrite {
			wrote = f
			ft.reply(opLightingWrite, f.Seq, nil)
		}
	}
	err := d.WriteLights(context.Background(), []Light{
		{Zone: 1, R: 255, G: 1, B: 2, Brightness: 200, Data4: 0x34, Data5: 0x85},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{6, 255, 1, 2, 0x34, 0x85, 200}
	if !bytes.Equal(wrote.Payload, want) {
		t.Fatalf("payload = % x, want % x", wrote.Payload, want)
	}
}

func TestButtonMappingReadWrite(t *testing.T) {
	var wrote protocol.Frame
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		switch f.Opcode {
		case codePhysicalKeysRead:
			ft.reply(codePhysicalKeysRead, f.Seq, []byte{9, 0x10, 0x01, 0x88, 0x0d, 0x84, 0x0b, 0x82, 0x5d, 0x82})
		case codeMappingsRead:
			ft.reply(codeMappingsRead, f.Seq, []byte{0})
		case opMappingsWrite:
			if wrote.Opcode == 0 {
				wrote = f
			}
			ft.reply(opMappingsWrite, f.Seq, []byte{2, 0xdf, 0xaa})
		}
	}
	ctx := context.Background()
	m, err := d.ReadButtonMappings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Pairs) != 16 || m.Pairs[0].Input != KeyA || m.Pairs[0].Output != KeyA {
		t.Fatalf("mappings = %+v", m)
	}
	m.Pairs[0].Output = KeyB
	if err := d.WriteButtonMappings(ctx, *m); err != nil {
		t.Fatal(err)
	}
	if len(wrote.Payload) < 3 || wrote.Payload[0] != 16 || wrote.Payload[1] != byte(KeyB) {
		t.Fatalf("write payload = %x", wrote.Payload)
	}
}

func TestTurboReadWrite(t *testing.T) {
	var wrote protocol.Frame
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		switch f.Opcode {
		case codeTurboKeys:
			ft.reply(codeTurboKeys, f.Seq, []byte{6, 8, 1, 0x88, 8, 1, 0x88})
		case codeTurboSettings:
			ft.reply(codeTurboSettings, f.Seq, []byte{13, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0x58, 0x02, 0x58, 0x02})
		case opTurboWrite:
			wrote = f
			ft.reply(opTurboWrite, f.Seq, []byte{2, 0xdf, 0xaa})
		}
	}
	ctx := context.Background()
	turbo, err := d.ReadTurboSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(turbo.Supported) != 8 || turbo.Speed != 8 {
		t.Fatalf("turbo = %+v", turbo)
	}
	turbo.Keys[0].Mode = TurboManual
	if err := d.WriteTurboSettings(ctx, *turbo); err != nil {
		t.Fatal(err)
	}
	if len(wrote.Payload) != 14 || wrote.Payload[4]&1 == 0 {
		t.Fatalf("turbo write payload = %x", wrote.Payload)
	}
}

func TestReadWriteAnalogSettings(t *testing.T) {
	var stickWrite, triggerWrite protocol.Frame
	stickRaw := []byte{14, 10, 0, 0x55, 0x55, 0xaa, 0xaa, 0x04, 10, 0, 0x55, 0x55, 0xaa, 0xaa, 0x04}
	triggerRaw := []byte{14, 2, 2, 0x55, 0x55, 0xaa, 0xaa, 0x04, 2, 2, 0x55, 0x55, 0xaa, 0xaa, 0x04}
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		switch f.Opcode {
		case codeStickSettingsRead:
			ft.reply(codeStickSettingsRead, f.Seq, stickRaw)
		case codeTriggerSettingsRead:
			ft.reply(codeTriggerSettingsRead, f.Seq, triggerRaw)
		case opStickSettingsWrite:
			stickWrite = f
			ft.reply(opStickSettingsWrite, f.Seq, nil)
		case opTriggerSettingsWrite:
			triggerWrite = f
			ft.reply(opTriggerSettingsWrite, f.Seq, nil)
		}
	}
	ctx := context.Background()
	stick, err := d.ReadStickSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	trigger, err := d.ReadTriggerSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !stick.Swap || !trigger.Swap {
		t.Fatalf("swap flags not decoded")
	}
	stick.Left.InvertX = true
	trigger.Swap = false
	if err := d.WriteStickSettings(ctx, *stick); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteTriggerSettings(ctx, *trigger); err != nil {
		t.Fatal(err)
	}
	if got := stickWrite.Payload[7]; got&1 == 0 || got&4 == 0 {
		t.Fatalf("stick flags = 0x%02x", got)
	}
	if got := triggerWrite.Payload[7]; got&4 != 0 {
		t.Fatalf("trigger swap flag still set: 0x%02x", got)
	}
}

func TestReadMacroLayoutRLE(t *testing.T) {
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		if f.Opcode == codeMacroLayout && bytes.Equal(f.Payload, []byte{0, 5}) {
			ft.reply(codeMacroLayout, f.Seq, []byte{
				0x0b, 0x12, 0x12, 0x13, 0x0d, 0x84, 0x01, 0x88, 0x0b, 0x82, 0x5d, 0x82,
			})
		}
	}
	layout, err := d.ReadMacroLayout(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := MacroLayout{
		KeyL3D, KeyR3D, KeyDpadDown, KeyDpadUp, KeyDpadRight, KeyDpadLeft,
		KeyA, KeyB, KeyX, KeyY, KeyLB, KeyRB, KeyLT, KeyRT, KeyL3, KeyR3,
		0x5d, 0x5e,
	}
	if len(layout) != len(want) {
		t.Fatalf("layout len = %d, want %d: %v", len(layout), len(want), layout)
	}
	for i := range want {
		if layout[i] != want[i] {
			t.Fatalf("layout[%d] = 0x%x, want 0x%x", i, layout[i], want[i])
		}
	}
}

func TestReadWriteMotorConfig(t *testing.T) {
	var wrote protocol.Frame
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		switch f.Opcode {
		case codeMotorRead:
			ft.reply(codeMotorRead, f.Seq, []byte{8, 10, 20, 30, 40, 1, 2, 3, 4})
		case opMotorWrite:
			wrote = f
			ft.reply(opMotorWrite, f.Seq, nil)
		}
	}
	ctx := context.Background()
	m, err := d.ReadMotorConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m.Left != 10 || m.RightShock != 40 || m.OffTimes != [4]byte{1, 2, 3, 4} {
		t.Fatalf("motor = %+v", m)
	}
	m.Left = 50
	if err := d.WriteMotorConfig(ctx, m); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wrote.Payload, []byte{8, 50, 20, 30, 40, 1, 2, 3, 4}) {
		t.Fatalf("motor payload = % x", wrote.Payload)
	}
}

func TestMacroEncodeParseRoundTrip(t *testing.T) {
	layout := MacroLayout{KeyA, KeyB, KeyX, KeyY, KeyLB, KeyRB}
	m := Macro{
		Slot: 0,
		Loop: 500 * time.Millisecond,
		Steps: []MacroStep{
			{Duration: 120 * time.Millisecond, Pause: 180 * time.Millisecond, Buttons: []KeyCode{KeyA}},
			{Duration: 120 * time.Millisecond, Pause: 200 * time.Millisecond, Buttons: []KeyCode{KeyB}},
			{Duration: 200 * time.Millisecond, Pause: 100 * time.Millisecond, Buttons: []KeyCode{KeyA, KeyB}},
		},
	}
	raw, err := EncodeMacro(m, layout)
	if err != nil {
		t.Fatal(err)
	}
	if raw[0] != 32 {
		t.Fatalf("size = %d, want 32", raw[0])
	}
	back, err := ParseMacro(raw, layout)
	if err != nil {
		t.Fatal(err)
	}
	if back.Loop != m.Loop || len(back.Steps) != 3 {
		t.Fatalf("macro = %+v", back)
	}
	if len(back.Steps[0].Buttons) != 1 || back.Steps[0].Buttons[0] != KeyA {
		t.Fatalf("step 0 = %+v", back.Steps[0])
	}
	if len(back.Steps[2].Buttons) != 2 {
		t.Fatalf("step 2 = %+v", back.Steps[2])
	}
	for i, want := range [][2]time.Duration{{120, 180}, {120, 200}, {200, 100}} {
		if got := back.Steps[i]; got.Duration != want[0]*time.Millisecond || got.Pause != want[1]*time.Millisecond {
			t.Fatalf("step %d timing = %s / %s, want %s / %s", i, got.Duration, got.Pause, want[0]*time.Millisecond, want[1]*time.Millisecond)
		}
	}
}

func TestMacroButtonsStartAtWireBitEight(t *testing.T) {
	layout := MacroLayout{KeyL3D, KeyR3D, KeyDpadDown, KeyDpadUp, KeyDpadRight, KeyDpadLeft, KeyA, KeyB}
	raw, err := EncodeMacro(Macro{Steps: []MacroStep{{
		Duration: 20 * time.Millisecond,
		Pause:    20 * time.Millisecond,
		Buttons:  []KeyCode{KeyA},
	}}}, layout)
	if err != nil {
		t.Fatal(err)
	}
	row := raw[3:8]
	if row[0] != 0x88 || row[1] != 0x10 || row[2] != 0 {
		t.Fatalf("A mask = %x, want neutral sticks and bit 12", row[:3])
	}
	back, err := ParseMacro(raw, layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Steps) != 1 || len(back.Steps[0].Buttons) != 1 || back.Steps[0].Buttons[0] != KeyA {
		t.Fatalf("parsed buttons = %+v, want A", back.Steps)
	}
}

func TestMacroStickDirectionsRoundTrip(t *testing.T) {
	layout := MacroLayout{KeyL3D, KeyR3D, KeyA}
	raw, err := EncodeMacro(Macro{Steps: []MacroStep{{
		Duration:   20 * time.Millisecond,
		Pause:      20 * time.Millisecond,
		LeftStick:  StickRight,
		RightStick: StickDownLeft,
	}}}, layout)
	if err != nil {
		t.Fatal(err)
	}
	if raw[3] != 0x52 {
		t.Fatalf("stick nibbles = 0x%02x, want 0x52", raw[3])
	}
	if raw[8] != 0x88 {
		t.Fatalf("release row sticks = 0x%02x, want neutral 0x88", raw[8])
	}
	back, err := ParseMacro(raw, layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Steps) != 1 ||
		back.Steps[0].LeftStick != StickRight ||
		back.Steps[0].RightStick != StickDownLeft {
		t.Fatalf("parsed stick step = %+v", back.Steps)
	}
}

func TestMacroWritesReleaseRowAndLittleEndianTicks(t *testing.T) {
	layout := MacroLayout{KeyA}
	raw, err := EncodeMacro(Macro{
		Steps: []MacroStep{{Duration: 120 * time.Millisecond, Pause: 180 * time.Millisecond, Buttons: []KeyCode{KeyA}}},
	}, layout)
	if err != nil {
		t.Fatal(err)
	}
	if raw[0] != 12 || len(raw) != 3+5*2 {
		t.Fatalf("record size = %d, length %d; want two rows", raw[0], len(raw))
	}
	if got := int(raw[3+3]) | int(raw[3+4])<<8; got != 24 {
		t.Fatalf("hold ticks = %d, want 24 little-endian", got)
	}
	if raw[8] != 0x88 || raw[9] != 0 || raw[10] != 0 {
		t.Fatalf("release row mask = %x, want neutral sticks and no buttons", raw[8:11])
	}
	if got := int(raw[11]) | int(raw[12])<<8; got != 36 {
		t.Fatalf("pause ticks = %d, want 36 little-endian", got)
	}
	back, err := ParseMacro(raw, layout)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Steps) != 1 || back.Steps[0].Pause != 180*time.Millisecond {
		t.Fatalf("parsed release = %+v", back.Steps)
	}
}

func TestWriteMacroUsesSlotAndChunkTags(t *testing.T) {
	var frames []protocol.Frame
	var record []byte
	d, ft := newTestDevice(t, nil)
	ft.handle = func(f protocol.Frame) {
		switch f.Opcode {
		case opMacroWrite:
			frames = append(frames, f)
			record = append(record, f.Payload...)
			ft.reply(opMacroWrite, f.Seq, []byte{2, 0xdf, 0xaa})
		case codeMacroRead:
			ft.reply(codeMacroRead, f.Seq, record)
		}
	}
	layout := MacroLayout{KeyA, KeyB, KeyX, KeyY, KeyLB, KeyRB}
	m := Macro{Slot: 2, Steps: []MacroStep{
		{Duration: 100 * time.Millisecond, Buttons: []KeyCode{KeyA}},
		{Duration: 100 * time.Millisecond},
		{Duration: 100 * time.Millisecond, Buttons: []KeyCode{KeyB}},
	}}
	if err := d.WriteMacro(context.Background(), m, layout); err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 {
		t.Fatalf("got %d chunks, want 2", len(frames))
	}
	for i, f := range frames {
		if f.Len>>5 != 2 {
			t.Fatalf("chunk %d length tag = %d, want slot 2", i, f.Len>>5)
		}
		if tag := (f.Seq >> 3) & 0xf; tag != byte(i) {
			t.Fatalf("chunk %d seq tag = %d", i, tag)
		}
	}
}

func TestMacroValidation(t *testing.T) {
	layout := MacroLayout{KeyA}
	if _, err := EncodeMacro(Macro{Slot: 0, Steps: []MacroStep{{Duration: time.Millisecond}}}, layout); err == nil {
		t.Fatal("expected short-duration error")
	}
	if _, err := EncodeMacro(Macro{Slot: 0, Steps: []MacroStep{{Duration: 20 * time.Millisecond, Buttons: []KeyCode{KeyB}}}}, layout); err == nil {
		t.Fatal("expected key-not-in-layout error")
	}
}

func TestMotorShutdownTime(t *testing.T) {
	m := MotorConfig{}
	if err := m.SetShutdownAfter(10 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := m.ShutdownAfter(); got != 10*time.Minute {
		t.Fatalf("shutdown = %s, want 10m", got)
	}
	m.SetShutdownInfinite()
	if !m.ShutdownInfinite() {
		t.Fatal("infinite marker not set")
	}
}

func TestParseSensorAndCalibration(t *testing.T) {
	payload := []byte{0x0e, 0, 0x5c, 0x36, 0xef, 0x4b, 0x13, 0xb5, 0x1a, 0x06, 0, 0xfd, 0xff, 1, 0}
	s, err := ParseSensorPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	if s.Accel != [3]int16{-4298, 4939, 6837} || s.Gyro != [3]int16{6, -3, 1} {
		t.Fatalf("sensor = %+v", s)
	}
	samples := make([]SensorFrame, 20)
	for i := range samples {
		samples[i] = SensorFrame{Accel: [3]int16{0, 0, 4096}, Gyro: [3]int16{10, -20, 30}}
	}
	c, err := CalibrateGyro(samples, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if c.Bias != [3]float64{10, -20, 30} || c.StdDev != [3]float64{} || c.AccelG != 1 {
		t.Fatalf("calibration = %+v", c)
	}
}
