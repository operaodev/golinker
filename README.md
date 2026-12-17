# GoLinker


[English](README.md) | [Español](docs/README.es.md) | [Русский](docs/README.ru.md) | [日本語](docs/README.ja.md) | [中文](docs/README.zh.md) | [Português](docs/README.pt.md)

GoLinker is a Go library implementing the **KeyLinker** controller configuration protocol used by many Bluetooth gamepads. The application owns discovery, pairing, BLE/HID connections and notifications; GoLinker builds and parses protocol frames, serializes requests, and keeps a cached view of every configuration read from the controller.

See [PROTOCOL.md](PROTOCOL.md) for the full wire reference.

## How the KeyLinker protocol works

Compatible controllers expose a GATT configuration service:

| Role | UUID |
| --- | --- |
| Primary service | `d7f010e0-660d-46e9-96c3-19c4148bdab5` |
| Write characteristic | `d7f010e1-660d-46e9-96c3-19c4148bdab5` |
| Notify characteristic | `d7f010e2-660d-46e9-96c3-19c4148bdab5` |
| Alternate service | `00010203-0405-0607-0809-0a0b0c0d1912` |

A plaintext frame is:

```text
[opcode] [len] [seq] [rand] [payload...] [checksum]
```

- `len` is the total frame length (`payload + 5`).
- `seq` correlates each response with its request.
- The checksum is a folding table checksum; frames are obfuscated with a reversible XOR transform before writing to the characteristic.
- Some operations use **packed frames** where the high bits of `len` carry a tag and the high bits of `seq` carry a chunk tag.
- Responses normally arrive on the notify characteristic wrapped in opcode `0x19` and echo the request `seq`.

The session flow is: connect and subscribe notifications, handshake `0x16 [03 DF A9 01]`, read device info `0x91` and capabilities `0xB0 [00 01]`, then read/write configuration records. Records larger than the packet limit are read/written in chunks (`0xB6`, `0xB7`, `0xB0` kinds 3/4/5, `0xB5`, writes `0x34`-`0x37`).

GoLinker implements this layer:

- `Transport` is the only connection boundary.
- `Open` checks compatibility from `ServiceUUIDs`, performs the handshake, loads `DeviceInfo`, `Capabilities` and every feature cache.
- A single worker serializes commands, while a read loop dispatches notification responses by sequence/opcode.
- All `Read*` methods return a copy of the cache loaded by `Open`.
- `Write*` methods validate against the cached firmware layout, preserve undecoded raw bytes/flags, send the protocol frame(s), and update the cache only after the controller acknowledges.
- `Reset*` methods write the documented default/identity configuration for that feature.

## Quick start

Implement `Transport` over the already-connected controller:

```go
type Transport interface {
    Write(ctx context.Context, frame []byte) error
    Notifications() <-chan []byte
    // ServiceUUIDs returns the GATT service UUIDs advertised by the controller.
    ServiceUUIDs() []string
}
```

`Notifications` must yield the encrypted notification bytes unchanged; the application keeps the subscription alive and forwards every notification.

```go
if !golinker.IsCompatible(advertisedUUIDs) {
    return golinker.ErrIncompatible
}

dev, err := golinker.Open(ctx, transport, golinker.WithTimeout(2*time.Second))
if err != nil {
    return err
}
defer dev.Close()
```

`Open` returns an error if the controller does not advertise a compatible service, if the handshake fails, or if an initial configuration read fails. `WithTimeout` changes the per-request timeout (default 5 seconds). `Close` stops the worker/read loop and cancels any background firmware lookup; it never closes the application's transport.

Compatibility helpers can be used before connecting:

```go
golinker.IsCompatibleService(uuid) // case-insensitive check of one UUID
golinker.IsCompatible(serviceUUIDs) // true if any advertised UUID matches
```

## Identity and firmware information

```go
info, err := dev.ReadInfo(ctx)
// info.VID, info.PID, info.Version, info.Model, info.Sensor, info.RawHex...

caps, err := dev.ReadCapabilities(ctx)
// caps.MotorCount, caps.Motors, caps.LightZones, caps.Lights,
// caps.MacroSlots, caps.Macros, caps.Turbo, caps.ChangeKey,
// caps.TriggerLeft/Right, caps.RockerLeft/Right, caps.Sensor...
```

`ReadInfo` reads `0x91` (VID/PID/firmware version/model/sensor flags); `ReadCapabilities` reads the 11-byte capability block from `0xB0 [00 01]`. The feature caches use these values to detect motors, lighting zones and macro slots.

### Firmware release lookup

`Open` starts the firmware metadata HTTP lookup in a background goroutine, so opening the device does not wait for the network. The lookup compares the controller version from `ReadInfo` with the published release:

```go
dev.FirmwareDone() // closes when the HTTP lookup finishes

select {
case <-dev.FirmwareDone():
    status, err := dev.ReadFirmware(ctx)
    if err != nil {
        // show lookup error
    } else {
        // UI: status.Current, status.LatestVersion, status.Updated, status.Release
    }
default:
    // UI: "checking firmware..."
}
```

`ReadFirmware(ctx)` waits for completion if called earlier and returns a copy of `FirmwareStatus` (`Current *DeviceInfo`, `LatestVersion`, `Updated`, `Release *FirmwareRelease`). A network/HTTP error is returned here, not from `Open`. OTA flashing is not implemented.

## Feature usage

### Button remapping (`Change Key`)

```go
mapping, err := dev.ReadButtonMapping(ctx)
for i := range mapping.Entries {
    if mapping.Entries[i].Input == golinker.ButtonA {
        mapping.Entries[i].Output = golinker.ButtonB
    }
}
// or: mapping, err = mapping.WithOutput(golinker.ButtonA, golinker.ButtonB)
err = dev.WriteButtonMapping(ctx, mapping)

err = dev.ResetButtonMapping(ctx) // identity mapping: every button maps to itself
```

- `ButtonMapping.Entries` is ordered by the controller's physical key layout; `Input` is the physical button and `Output` the emitted button.
- Named buttons: `ButtonA/B/X/Y`, `ButtonUp/Down/Left/Right`, `ButtonL1/L2/L3`, `ButtonR1/R2/R3`, `ButtonPlus/Minus`. Unknown firmware key codes are preserved as `Key0xNN`.
- Wire format `0xB6`/`0x36`: the write is a delta table in physical order (`0` means keep physical button) split into 15-byte chunks. `Reset` writes identity deltas.

### Joysticks and triggers

Both use the shared `AnalogCurve` (`[x1, y1, x2, y2]` in a `0..255` grid; response runs from `(0,0)` through both points to `(255,255)`):

```go
var curve golinker.AnalogCurve = golinker.AnalogCurveQuick
// Presets: AnalogCurveDefault, Quick, Slow, Smooth, Fine
// Custom values are any valid ordered curve:
curve = golinker.AnalogCurve{40, 20, 200, 230}
if !curve.Valid() { /* x1 > x2, y1 > y2, or jump at rest */ }
```

`Center` and `Range` are raw firmware bytes (`0..255`), not percentages. Defaults used by resets are `2` and `2`.

```go
joys, err := dev.ReadJoysticks(ctx)
joys.Left.ReverseX = true
joys.Left.Curve = golinker.AnalogCurveSmooth
joys.Exchange = false
err = dev.WriteJoysticks(ctx, joys)
err = dev.ResetJoysticks(ctx)

trig, err := dev.ReadTriggers(ctx)
trig.Right.Curve = golinker.AnalogCurve{0, 0, 120, 220}
trig.Exchange = true
err = dev.WriteTriggers(ctx, trig)
err = dev.ResetTriggers(ctx)
```

- `JoystickSide { Center, Range, Curve, ReverseX, ReverseY }`; `Joysticks { Left, Right, Exchange }` (`0xB1`/`0x31`).
- `TriggerSide { Center, Range, Curve }`; `Triggers { Left, Right, Exchange }` (`0xB2`/`0x32`).
- `Exchange` swaps left/right sides in the firmware (`bit 2` of both side flag bytes). Joysticks also store `ReverseX`/`ReverseY` in bits 0/1.
- `ResetJoysticks`/`ResetTriggers` set both sides to center `2`, range `2`, `AnalogCurveDefault`, and clear reverse/exchange flags.

### Lighting

```go
zones, err := dev.ReadLightingZones(ctx)
// zones.Entries has one Lighting entry per firmware-reported zone
l := &zones.Entries[0]
l.Color = golinker.RGB{R: 255, G: 0, B: 0}
l.Brightness = 200
l.Breathing = true
l.Speed = 512 // 0..2047 (11-bit wire field)
err = dev.WriteLightingZones(ctx, zones)
```

- `LightingZones.Entries` length must match the number of lighting zones detected from `Capabilities` (`LightZones`); writing a different count fails.
- Wire format `0xB7`/`0x37`: 6 bytes per zone (`R,G,B, speed low byte, speed high bits + breathing bit, brightness`), chunks of 15 bytes.
- There is no `ResetLightingZones`; read, edit and write back the zones.

### Vibration and inactivity shutdown

```go
v, err := dev.ReadVibration(ctx)
for i := range v.Motors {
    v.Motors[i].Percent = golinker.VibrationStrong // 0.75
}
v.ShutdownAfter = 2 * time.Minute
v.ShutdownInfinite = false
err = dev.WriteVibration(ctx, v)

err = dev.ResetVibration(ctx) // all detected motors to 0.5, preserves shutdown setting
```

- `Vibration.Motors` has one `Motor{Percent}` per motor detected from `Capabilities` (`MotorCount`/`Motors`).
- `Percent` is normalized `0..1` and clamped on write; wire byte is `round(percent * 255)`. Presets: `VibrationWeak (0.25)`, `Medium (0.5)`, `Strong (0.75)`, `Maximum (1.0)`, `Default (0.5)`.
- Shutdown bytes 5..8 of `0xB3`: `ShutdownInfinite` writes `FF FF FF FF`; otherwise `ShutdownAfter` is encoded as 5 ms units in a 32-bit little-endian field.
- Writing motor configuration stores intensity settings; it does **not** make the controller vibrate. Host activation (XInput/HID rumble) is an application concern.

### Turbo

```go
turbo, err := dev.ReadTurboMapping(ctx)
// turbo.Entries lists the buttons reported by 0xB0 kind 4, e.g. A,B,X,Y,L1,R1,L2,R2
for i := range turbo.Entries {
    if turbo.Entries[i].Button == golinker.ButtonA {
        turbo.Entries[i].Mode = golinker.TurboModeManual // off, manual, auto
    }
}
turbo.Speed = golinker.TurboSpeedQuick // 1..30; presets Slow=10, Medium=20, Quick=30
err = dev.WriteTurboMapping(ctx, turbo)
err = dev.ResetTurboMapping(ctx) // all modes off; speed and undecoded bytes preserved
```

- Supported buttons and auto-capable subset are read from `0xB0 [chunk, 04]` and validated against the mapping order.
- `TurboSpeed` is `1..30`; out-of-range values are clamped to min/max. `TurboMapping` uses the 14-byte `0xB4` record and `0x34` write; undecoded bytes/global keys are preserved.
- Modes are `TurboModeOff`, `TurboModeManual`, `TurboModeAuto`.

### Macros

```go
macros, err := dev.ReadMacros(ctx)
// macros.Entries: slots 0..3 correspond to buttons A, B, X, Y.
// Extra firmware slots are present with empty Button.

m := golinker.Macro{
    Loop:   true,
    Repeat: 500 * time.Millisecond, // loop interval; 0/disabled when Loop=false
    Steps: []golinker.MacroStep{
        {Duration: 120 * time.Millisecond, Pause: 80 * time.Millisecond,
            Buttons: []golinker.Button{golinker.ButtonA, golinker.ButtonUp, golinker.ButtonRight}},
        {Duration: 120 * time.Millisecond, Pause: 80 * time.Millisecond,
            Buttons: []golinker.Button{golinker.ButtonB},
            LeftStick: golinker.StickUpLeft, RightStick: golinker.StickDownRight},
    },
}
err = dev.WriteMacro(ctx, golinker.ButtonA, m)
err = dev.ResetMacros(ctx)
```

Macro rules:

- Accepted buttons: `A/B/X/Y`, D-pad, `L1/L2/L3`, `R1/R2/R3`, `Plus/Minus`.
- D-pad diagonals are combinations of one vertical (`Up`/`Down`) and one horizontal (`Left`/`Right`) in the same step; at most one vertical + one horizontal per step (no 3-direction or same-axis duplicates).
- `StickDirection`: `StickNeutral`, `StickUp`, `StickUpRight`, `StickRight`, `StickDownRight`, `StickDown`, `StickDownLeft`, `StickLeft`, `StickUpLeft`; one direction per stick per step.
- `Duration` and nonzero `Pause` must be `>= 20ms` and multiples of `5ms`; `Pause == 0` encodes as `20ms`. Maximum is `65535 * 5ms`.
- Empty steps (no buttons and neutral sticks) are discarded before encoding. After filtering, there must be ≥1 active step and at most 8 active steps (16 wire rows; each step emits press + release rows).
- `Loop=true` requires `Repeat > 0`, a multiple of `5ms`, max `4095 * 5ms` (`20.475s`); `Loop=false` requires `Repeat == 0`.
- Macro layout is read from `0xB0 [chunk, 05]` (RLE); slot count comes from `Capabilities`. Writes use `0x35` with slot as length tag and chunk as sequence tag, 15-byte chunks with 150ms settle gaps. `ResetMacros` configures the first four A/B/X/Y slots to emit their corresponding button (100ms press, 20ms pause) and clears extra slots to empty.
- On tested G6V2 firmware a looping macro needs at least two active steps to repeat when triggered by a single press.

### Diagnostics

`RawRequest(ctx, opcode, payload)` sends a simple request and returns the raw response payload without interpreting it; use it only for diagnostics or experimental opcodes.

## Notes and limitations

- Per-controller features vary; always use the cached `Capabilities` and the feature entry lists instead of assuming counts.
- On-device curves are two control points; the firmware interpolation between points is not computed by this library.
- Gyroscope/IMU reading, host calibration and axis processing (deadzone/curves/smoothing) belong to the application; only the configuration protocol is implemented here.
- Persistent gyro sensitivity/radius mapping and firmware OTA updates are not implemented.
- Raw flags and unknown bytes in config records are preserved on write; invalid values return errors before any frame is sent.
