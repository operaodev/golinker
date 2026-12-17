package golinker

import (
	"context"
	"encoding/hex"
	"fmt"
)

const (
	opDeviceInfo     = 0x91
	codeCapabilities = 0xb0
)

// DeviceInfo is the identity returned by configuration code 0x91.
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

func (i *DeviceInfo) clone() *DeviceInfo {
	if i == nil {
		return nil
	}
	out := *i
	out.Raw = append([]byte(nil), i.Raw...)
	return &out
}

// ParseDeviceInfo accepts both the raw code-0x91 payload and the extra leading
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

func (c *Capabilities) clone() *Capabilities {
	if c == nil {
		return nil
	}
	out := *c
	out.Raw = append([]byte(nil), c.Raw...)
	out.Motors = append([]bool(nil), c.Motors...)
	out.Macros = append([]bool(nil), c.Macros...)
	out.Lights = append([]bool(nil), c.Lights...)
	return &out
}

func capabilityBit(v byte, n uint) bool { return v&(1<<n) != 0 }

// ParseCapabilities decodes the 11-byte feature payload.
func ParseCapabilities(payload []byte) (*Capabilities, error) {
	if len(payload) < 11 {
		return nil, fmt.Errorf("golinker: capability payload too short: got %d bytes, want >= 11", len(payload))
	}
	c := &Capabilities{
		Raw:    append([]byte(nil), payload...),
		RawHex: hex.EncodeToString(payload),
		Motors: make([]bool, 4),
		Macros: make([]bool, 8),
		Lights: make([]bool, 4),
	}
	c.Rocker3D = payload[1] > 0
	c.RockerRight, c.RockerLeft = capabilityBit(payload[1], 0), capabilityBit(payload[1], 1)
	c.Trigger = payload[2] > 0
	c.TriggerRight, c.TriggerLeft = capabilityBit(payload[2], 0), capabilityBit(payload[2], 1)
	for i := range c.Motors {
		c.Motors[i] = capabilityBit(payload[3], uint(i))
		if c.Motors[i] {
			c.MotorCount++
		}
	}
	c.Turbo = payload[4] > 0
	for i := range c.Macros {
		c.Macros[i] = capabilityBit(payload[5], uint(i))
		if c.Macros[i] {
			c.MacroSlots++
		}
	}
	c.ChangeKey = payload[6] > 0
	for i := range c.Lights {
		c.Lights[i] = capabilityBit(payload[7], uint(i))
		if c.Lights[i] {
			c.LightZones++
		}
	}
	c.EQ = payload[8] > 0
	f9 := payload[9]
	c.NFCZones = int(f9 & 0x0f)
	c.GamepadRight = capabilityBit(f9, 4)
	c.GamepadLeft = capabilityBit(f9, 5)
	c.GamepadPro = capabilityBit(f9, 6)
	c.NFC = capabilityBit(f9, 7) || c.NFCZones > 0
	c.Sensor = payload[10] > 0
	return c, nil
}

func (d *Device) readInfo(ctx context.Context) (*DeviceInfo, error) {
	f, err := d.requestSimple(ctx, opDeviceInfo, nil, true)
	if err != nil {
		return nil, err
	}
	return ParseDeviceInfo(f.Payload)
}

func (d *Device) readCapabilities(ctx context.Context) (*Capabilities, error) {
	f, err := d.requestSimple(ctx, codeCapabilities, []byte{0, 1}, true)
	if err != nil {
		return nil, err
	}
	return ParseCapabilities(f.Payload)
}

// ReadInfo returns the device identity loaded by Open.
func (d *Device) ReadInfo(ctx context.Context) (*DeviceInfo, error) {
	var out *DeviceInfo
	err := d.submit(ctx, func() error {
		out = d.info.clone()
		return nil
	})
	return out, err
}

// ReadCapabilities returns the capability block loaded by Open.
func (d *Device) ReadCapabilities(ctx context.Context) (*Capabilities, error) {
	var out *Capabilities
	err := d.submit(ctx, func() error {
		out = d.capabilities.clone()
		return nil
	})
	return out, err
}
