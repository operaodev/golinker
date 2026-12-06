package golinker

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"time"
)

// DeviceInfo is the identity returned by configuration code 145.
type DeviceInfo struct {
	Raw             []byte `json:"-"`
	RawHex          string `json:"raw_hex"`
	VID             string `json:"vid"`
	PID             string `json:"pid"`
	DeviceID        int    `json:"device_id"`
	Version         string `json:"version"`
	OriginalVersion string `json:"original_version"`
	Model           int    `json:"model"`
	Sensor          bool   `json:"sensor"`
	IsNew2Ver       int    `json:"is_new_2_ver"`
	ConfigByte      byte   `json:"config_byte"`
}

// ParseDeviceInfo accepts both the raw code-145 payload and the extra leading
// byte used by some firmware revisions.
func ParseDeviceInfo(payload []byte) (*DeviceInfo, error) {
	raw := payload
	if len(payload) >= 8 {
		raw = payload[1:]
	}
	if len(raw) < 7 {
		return nil, fmt.Errorf("golinker: device-info payload too short: got %d bytes, want >= 7", len(raw))
	}
	cfg := raw[6]
	model := int(cfg & 0x0f)
	sensor := cfg&0x10 != 0
	newVer := int(cfg >> 5)
	if newVer == 2 && (model == 0 || model == 7 || model == 8) {
		newVer = 1
	}
	pid := fmt.Sprintf("%02x%02x", raw[2], raw[3])
	var pidNum int
	_, _ = fmt.Sscanf(pid, "%x", &pidNum)
	return &DeviceInfo{
		Raw:             append([]byte(nil), payload...),
		RawHex:          hex.EncodeToString(payload),
		VID:             fmt.Sprintf("%02x%02x", raw[0], raw[1]),
		PID:             pid,
		DeviceID:        pidNum >> 12,
		Version:         fmt.Sprintf("%x.%02x", raw[4], raw[5]),
		OriginalVersion: fmt.Sprintf("%02x%02x", raw[4], raw[5]),
		Model:           model,
		Sensor:          sensor,
		IsNew2Ver:       newVer,
		ConfigByte:      cfg,
	}, nil
}

// Capabilities is the feature block returned by code 0xB0(0,1).
type Capabilities struct {
	Raw          []byte `json:"-"`
	RawHex       string `json:"raw_hex"`
	Rocker3D     bool   `json:"rocker_3d"`
	RockerLeft   bool   `json:"rocker_left"`
	RockerRight  bool   `json:"rocker_right"`
	Trigger      bool   `json:"trigger"`
	TriggerLeft  bool   `json:"trigger_left"`
	TriggerRight bool   `json:"trigger_right"`
	MotorCount   int    `json:"motor_count"`
	Motors       []bool `json:"motors"`
	Turbo        bool   `json:"turbo"`
	MacroSlots   int    `json:"macro_slots"`
	Macros       []bool `json:"macros"`
	ChangeKey    bool   `json:"change_key"`
	LightZones   int    `json:"light_zones"`
	Lights       []bool `json:"lights"`
	EQ           bool   `json:"eq"`
	NFC          bool   `json:"nfc"`
	NFCZones     int    `json:"nfc_zones"`
	GamepadPro   bool   `json:"gamepad_pro"`
	GamepadLeft  bool   `json:"gamepad_left"`
	GamepadRight bool   `json:"gamepad_right"`
	Sensor       bool   `json:"sensor"`
}

func bit(v byte, n uint) bool { return v&(1<<n) != 0 }

// ParseCapabilities decodes the 11-byte feature payload.
func ParseCapabilities(payload []byte) (*Capabilities, error) {
	if len(payload) < 11 {
		return nil, fmt.Errorf("golinker: capability payload too short: got %d bytes, want >= 11", len(payload))
	}
	c := &Capabilities{
		Raw: append([]byte(nil), payload...), RawHex: hex.EncodeToString(payload),
		Motors: make([]bool, 4), Macros: make([]bool, 8), Lights: make([]bool, 4),
	}
	c.Rocker3D = payload[1] > 0
	c.RockerRight, c.RockerLeft = bit(payload[1], 0), bit(payload[1], 1)
	c.Trigger = payload[2] > 0
	c.TriggerRight, c.TriggerLeft = bit(payload[2], 0), bit(payload[2], 1)
	for i := range c.Motors {
		c.Motors[i] = bit(payload[3], uint(i))
		if c.Motors[i] {
			c.MotorCount++
		}
	}
	c.Turbo = payload[4] > 0
	for i := range c.Macros {
		c.Macros[i] = bit(payload[5], uint(i))
		if c.Macros[i] {
			c.MacroSlots++
		}
	}
	c.ChangeKey = payload[6] > 0
	for i := range c.Lights {
		c.Lights[i] = bit(payload[7], uint(i))
		if c.Lights[i] {
			c.LightZones++
		}
	}
	c.EQ = payload[8] > 0
	f9 := payload[9]
	c.NFCZones = int(f9 & 0x0f)
	c.GamepadRight = bit(f9, 4)
	c.GamepadLeft = bit(f9, 5)
	c.GamepadPro = bit(f9, 6)
	c.NFC = bit(f9, 7) || c.NFCZones > 0
	c.Sensor = payload[10] > 0
	return c, nil
}

// KeyCode is a KeyLinker output button/key identifier.
type KeyCode uint16

const (
	KeyA         KeyCode = 0x01
	KeyB         KeyCode = 0x02
	KeyX         KeyCode = 0x03
	KeyY         KeyCode = 0x04
	KeyLB        KeyCode = 0x05
	KeyRB        KeyCode = 0x06
	KeyLT        KeyCode = 0x07
	KeyRT        KeyCode = 0x08
	KeySelect    KeyCode = 0x09
	KeyStart     KeyCode = 0x0a
	KeyL3        KeyCode = 0x0b
	KeyR3        KeyCode = 0x0c
	KeyDpadDown  KeyCode = 0x0d
	KeyDpadUp    KeyCode = 0x0e
	KeyDpadRight KeyCode = 0x0f
	KeyDpadLeft  KeyCode = 0x10
	KeyHome      KeyCode = 0x11
	KeyL3D       KeyCode = 0x12
	KeyR3D       KeyCode = 0x13
	KeyL4        KeyCode = 0x14
	KeyR4        KeyCode = 0x15
	KeyL5        KeyCode = 0x16
	KeyR5        KeyCode = 0x17
	KeyML        KeyCode = 0x18
	KeyMR        KeyCode = 0x19
	KeySensor    KeyCode = 0xdc
	KeyNone      KeyCode = 0x800
)

// Light describes one lighting zone. Data4/Data5 are preserved because the
// speed/breathing bits overlap; use SetSpeed/Breathing only if desired.
type Light struct {
	Zone       int  `json:"zone"`
	R          int  `json:"r"`
	G          int  `json:"g"`
	B          int  `json:"b"`
	Brightness int  `json:"brightness"`
	Speed      int  `json:"speed"`
	Breathing  bool `json:"breathing"`
	Data4      byte `json:"-"`
	Data5      byte `json:"-"`
}

func (l Light) wire() []byte {
	if l.Speed != 0 {
		l.SetSpeed(l.Speed)
	} else if l.Breathing {
		l.Data5 |= 0x80
	}
	return []byte{byte(l.R), byte(l.G), byte(l.B), l.Data4, l.Data5, byte(l.Brightness)}
}

func lightFromWire(zone int, data []byte) Light {
	l := Light{Zone: zone, R: int(data[0]), G: int(data[1]), B: int(data[2]), Data4: data[3], Data5: data[4], Brightness: int(data[5])}
	l.Speed = int(data[4]>>4&0x07)<<8 | int(data[3])
	l.Breathing = data[4]&0x80 != 0
	return l
}

// SetSpeed encodes a 0..2047 speed without changing the breathing bit.
// The app writes the low eight bits in Data4 and the three high bits into
// Data5 bits 4..6. Data5 bit 7 is the breathing/fade flag, not speed.
func (l *Light) SetSpeed(speed int) {
	if speed < 0 {
		speed = 0
	}
	if speed > 2047 {
		speed = 2047
	}
	l.Speed = speed
	l.Data4 = byte(speed & 0xff)
	breath := l.Data5 & 0x80
	if l.Breathing {
		breath = 0x80
	}
	l.Data5 = breath | byte((speed>>8)&0x07)<<4
}

// SetBreathing changes only the breathing flag.
func (l *Light) SetBreathing(on bool) {
	l.Breathing = on
	if on {
		l.Data5 |= 0x80
	} else {
		l.Data5 &^= 0x80
	}
}

// MotorConfig controls motor intensities and the off-time field. Levels use
// the firmware's raw 0..255 scale. OffTimes is preserved byte-for-byte because
// its four bytes encode a larger millisecond interval.
type MotorConfig struct {
	Left       int     `json:"left"`
	Right      int     `json:"right"`
	LeftShock  int     `json:"left_shock"`
	RightShock int     `json:"right_shock"`
	OffTimes   [4]byte `json:"off_times"`
}

func (m MotorConfig) wire() []byte {
	return []byte{8, byte(m.Left), byte(m.Right), byte(m.LeftShock), byte(m.RightShock), m.OffTimes[0], m.OffTimes[1], m.OffTimes[2], m.OffTimes[3]}
}

func motorFromWire(data []byte) (MotorConfig, error) {
	if len(data) < 9 {
		return MotorConfig{}, fmt.Errorf("golinker: motor payload too short: got %d bytes, want >= 9", len(data))
	}
	m := MotorConfig{Left: int(data[1]), Right: int(data[2]), LeftShock: int(data[3]), RightShock: int(data[4])}
	copy(m.OffTimes[:], data[5:9])
	return m, nil
}

// StickDirection is one of the eight analog directions, or Neutral. Its zero
// value is Neutral so existing callers keep writing centered sticks.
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

// String names the direction.
func (d StickDirection) String() string {
	switch d {
	case StickUp:
		return "up"
	case StickUpRight:
		return "up-right"
	case StickRight:
		return "right"
	case StickDownRight:
		return "down-right"
	case StickDown:
		return "down"
	case StickDownLeft:
		return "down-left"
	case StickLeft:
		return "left"
	case StickUpLeft:
		return "up-left"
	default:
		return "neutral"
	}
}

// MacroStep is one logical host-macro event: Buttons and stick directions are
// held for Duration, then released and the sequence waits Pause before the next
// event.
type MacroStep struct {
	Duration   time.Duration  `json:"duration"`
	Pause      time.Duration  `json:"pause"`
	Buttons    []KeyCode      `json:"buttons"`
	LeftStick  StickDirection `json:"left_stick"`
	RightStick StickDirection `json:"right_stick"`
}

// Macro is an on-device macro (M1-M6/ML/MR).
//
// The wire format addresses buttons by their position in the controller's
// macro key layout, not by an absolute key code. MacroLayout supplies that
// order. The layout is controller-specific and is supplied by the application
// or by a diagnostic run of the hardware test.
type Macro struct {
	Slot int `json:"slot"`
	// Loop is the repeat interval. Zero runs the macro once; a non-zero value
	// repeats it after that delay until the macro control is pressed again.
	// The wire field is 12 bits in 5 ms units.
	Loop   time.Duration `json:"loop"`
	Flags  byte          `json:"flags"` // high nibble of header byte 2; not fully decoded
	Layout MacroLayout   `json:"layout,omitempty"`
	Steps  []MacroStep   `json:"steps"`
	Raw    []byte        `json:"-"`
}

// MacroLayout is the ordered list of physical keys understood by a macro
// slot's bit grid. Index 0 is the first key bit on the wire.
type MacroLayout []KeyCode

// MacroSlotName returns the conventional name for slot 0..7.
func MacroSlotName(slot int) string {
	switch slot {
	case 0, 1, 2, 3, 4, 5:
		return fmt.Sprintf("M%d", slot+1)
	case 6:
		return "ML"
	case 7:
		return "MR"
	default:
		return fmt.Sprintf("macro-%d", slot)
	}
}

// MotorActivation is an optional capability for transports that can send a
// host-side rumble output report (for example Switch Pro Controller HID).
// It is deliberately separate from the KeyLinker configuration protocol.
type MotorActivation interface {
	Rumble(ctx context.Context, left, right float64, duration time.Duration) error
}

// clampPct clamps and rounds a 0..100 value.
func clampPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// pctToByte converts a 0..100 percentage to the 0..255 wire scale.
func pctToByte(v int) int {
	v = clampPct(v)
	return int(math.Round(float64(v) * 255.0 / 100.0))
}
