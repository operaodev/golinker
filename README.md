# GoLinker

![GoLinker gopher](images/golinker-gopher.png)

**GoLinker** is a reusable Go implementation of the configuration protocol used
by **KeyLinker**-compatible gamepads. It exposes typed protocol operations while
leaving discovery, connection ownership and UI concerns to the consuming
application.

The library is transport-agnostic: it works with BLE, a 2.4G receiver or any
other link as long as the application provides the vendor frames through the
small `Transport` interface.

For the protocol reference, see [PROTOCOL.md](PROTOCOL.md).

## Features

| Area | GoLinker API | Status |
| --- | --- | --- |
| Change Key | `ReadButtonMappings`, `WriteButtonMappings` | Implemented and persistence-tested |
| Joystick range/reverse/exchange | `ReadStickSettings`, `WriteStickSettings` | Implemented; two-point curve decoded |
| Joystick processing | `AxisProcessor` | Deadzone, scale, invert, X/Y swap, smoothing and curves |
| Trigger range/exchange | `ReadTriggerSettings`, `WriteTriggerSettings` | Implemented and persistence-tested |
| Trigger processing | `AxisProcessor.ApplyScalar` | Deadzone, scale, curve and smoothing |
| Motors | `ReadMotorConfig`, `WriteMotorConfig`, `Rumble` | Four intensities plus optional host activation |
| Inactivity shutdown | `MotorConfig.ShutdownAfter`, `SetShutdownAfter` | Implemented and persistence-tested |
| Turbo/combo | `ReadTurboSettings`, `WriteTurboSettings` | Implemented and persistence-tested |
| Macros | `ReadMacroLayout`, `ReadMacro`, `WriteMacro` | Digital buttons, 8-way stick directions and repeat interval |
| Lighting | `ReadLights`, `WriteLights` | RGB, brightness, speed and breathing/fade |
| Sensor calibration | `EnterSensorCalibration`, `CalibrateGyro` | Mode command and host bias calibration |
| Device info/capabilities | `Info`, `Capabilities` | Implemented |
| Live IMU | `StartSensor`, `SensorFrame` | BLE `0x5C` or HID `0x30`, depending on the visible service |
| Change Key to Sensor (`220`) | Button mapping `KeySensor` | Mapping implemented; sensitivity/radius pending |

## Installation

```bash
go get github.com/operaodev/golinker
```

## Usage

The application connects the controller and supplies an already-subscribed
transport:

```go
type Transport interface {
    Write(ctx context.Context, encryptedFrame []byte) error
    Notifications() <-chan []byte
}
```

Minimal session:

```go
dev, err := golinker.Open(ctx, transport)
if err != nil {
    return err
}
defer dev.Close()

info, _ := dev.Info(ctx)
caps, _ := dev.Capabilities(ctx)
lights, _ := dev.ReadLights(ctx)
motors, _ := dev.ReadMotorConfig(ctx)
```

Read and modify configuration:

```go
mappings, _ := dev.ReadButtonMappings(ctx)
sticks, _ := dev.ReadStickSettings(ctx)
triggers, _ := dev.ReadTriggerSettings(ctx)
turbo, _ := dev.ReadTurboSettings(ctx)
layout, _ := dev.ReadMacroLayout(ctx)
```

Always read first, preserve unknown fields, write, re-read and restore when the
operation is diagnostic.

### Compatibility checks

Compatibility is decided from the advertised GATT service UUIDs. No connection
is needed:

```go
if golinker.IsCompatible(advertisedServiceUUIDs) {
    // The device exposes a compatible configuration service.
}
```

For a single UUID, use `golinker.IsCompatibleService(uuid)`. The helper only
inspects advertisement data; connecting remains the application's decision.

### Analog processing

`AxisProcessor` is shared by joysticks, triggers and gyroscope data:

```go
stickAxis := golinker.NewAxisProcessor(golinker.AxisConfig{
    Deadzone:     0.08,
    DeadzoneMode: golinker.DeadzoneRadial,
    Rescale:      true,
    Invert:       [3]bool{false, true, false},
    Smoothing:    30 * time.Millisecond,
    Points: []golinker.CurvePoint{
        {Input: 0, Output: 0},
        {Input: 0.5, Output: 0.2},
        {Input: 1, Output: 1},
    },
})

left := stickAxis.Apply2D(golinker.Vector2{X: rawX, Y: rawY})
```

Use a separate processor per stream. Host-side processing is not stored in the
controller.

### On-device curves

`StickSideSettings.Curve` and `TriggerSideSettings.Curve` are `AnalogCurve`,
two control points stored as `[x1, y1, x2, y2]` in a `0..255` grid. The
response runs from `(0,0)` through both points to `(255,255)`. The two bytes of
a point are **not** required to match: KeyLinker's presets happen to put the
first point on the diagonal, but a custom curve may use any ordered points.

```go
side := sticks.Left
side.Curve = golinker.AnalogCurveQuick // preset

side.Curve = golinker.NewAnalogCurve( // custom
    golinker.AnalogCurvePoint{X: 40, Y: 20},
    golinker.AnalogCurvePoint{X: 200, Y: 230},
)
if !side.Curve.Valid() {
    // x1 > x2, y1 > y2, or a jump at rest.
}
```

Edit one point at a time with `WithFirst` and `WithSecond`; both keep the
points ordered. `PresetOf` reports which preset a curve matches, or
`AnalogCurvePresetCustom`.

### Firmware status

```go
status, err := dev.CheckFirmware(ctx)
if err == nil {
    fmt.Println(status.LatestVersion, status.Updated)
}
```

`CheckFirmware` reads `Info`, queries the product firmware service for the
published firmware and compares versions numerically. `FirmwareStatus.Release`
includes the hash, product name and download URL. OTA flashing is not
implemented by this library.

### Motor activation

`Device.Rumble` requires an optional host implementation:

```go
dev, _ := golinker.Open(ctx, transport, golinker.WithActivator(myRumble))
err := dev.Rumble(ctx, 0.7, 0.7, 800*time.Millisecond)
```

The configuration protocol stores motor intensity. It does not expose a
"vibrate now" command. Host activation uses HID or XInput when the controller
exposes one of those services.

## Hardware behavior and limitations

- **2.4G:** depends on the receiver. The configuration GATT service may coexist
  with an XInput gamepad service; it is not guaranteed.
- **IMU:** only claimed when BLE `0x5C` or HID `0x30` is actually observed. A
  capability bit alone is not treated as proof.
- **Motors:** XInput/HID expose left/right rumble channels; the four firmware
  intensities are grouped as `L+LQ` and `R+RQ`.
- **Lighting:** up to four zones fit in the payload. Fast blink and colour-swap
  effects are firmware-dependent and are not documented as persistent features.
- **Curves:** stick/trigger curves are two control points in the firmware's
  `0..255` grid. `AnalogCurve` stores `[x1, y1, x2, y2]`; the response runs from
  `(0,0)` through both points to `(255,255)`. Drag them with `WithFirst` and
  `WithSecond`, and use `Preset`/`PresetOf` for KeyLinker's Default, Quick,
  Slow, Smooth and Fine responses.
- **Macro playback:** storage and readback are verified when the firmware
  answers; the check is best-effort and time-bounded. Triggering depends on the
  physical control being bound to the macro slot. Each logical `MacroStep` is a
  hold followed by a neutral release row, so buttons and sticks are released
  between events. `Macro.Loop` is the repeat interval in 5 ms units (12-bit);
  zero runs the macro once, and a non-zero value repeats it after that delay
  until the macro control is pressed again. The high nibble in `Macro.Flags` is
  preserved, but its remaining bits are not decoded.
- **Gyroscope:** host bias calibration is implemented. Persistent sensitivity
  and radius for the Sensor `220` mapping are not decoded yet.
- **Sensor calibration:** the controller still requires its physical
  confirmation sequence.

## Testing with your controller

Hardware validation is a Go integration test, not a CLI. It loads `.env` from
the module root; `.env` is gitignored.

### 1. Prepare the controller

1. Pair or connect the controller to the computer.
2. If the configuration service is not visible, try the mode or cable the
   vendor documents for that model.
3. Note the advertised device name or its address from your Bluetooth tooling.

### 2. Create `.env`

```env
GOLINKER_HARDWARE=true
GOLINKER_DEVICE_NAME=My Controller
GOLINKER_DEVICE_ADDRESS=
GOLINKER_SCAN_TIMEOUT=10s
GOLINKER_ALLOW_WRITES=false
GOLINKER_DISABLE_HID=false
GOLINKER_DISABLE_XINPUT=false

GOLINKER_TEST_SERVICES=true
GOLINKER_TEST_INFO=true
GOLINKER_TEST_ANALOG=true
GOLINKER_TEST_MAPPINGS=true
GOLINKER_TEST_TURBO=true
GOLINKER_TEST_OTHER=true

# Physical interaction tests
GOLINKER_TEST_SENSOR=false
GOLINKER_TEST_BUTTONS=false
GOLINKER_TEST_STICKS=false
GOLINKER_TEST_TRIGGERS=false
GOLINKER_TEST_GYROMOTION=false
GOLINKER_INPUT_SECONDS=10
GOLINKER_REQUIRE_MOTION=false

# Write/restore and persistence tests
GOLINKER_TEST_LIGHTS=false
GOLINKER_TEST_MOTORS=false
GOLINKER_TEST_MACROS=false
GOLINKER_TEST_PERSIST=false
GOLINKER_TEST_LIGHTS4=false
GOLINKER_TEST_LIGHTFX=false
```

### 3. Run read-only checks

```powershell
go test -run TestHardware -v .
```

This reads services, device info, capabilities and the enabled configuration
blocks. It does not write until `GOLINKER_ALLOW_WRITES=true`.

### 4. Run write and persistence checks

```powershell
# Backs up, writes, re-reads and restores configuration.
$env:GOLINKER_ALLOW_WRITES="true"
go test -run TestHardware -v .

# Disconnects and reconnects to verify persistence.
$env:GOLINKER_TEST_PERSIST="true"
go test -run TestHardwarePersistence -v .
```

Keep writes disabled unless you are testing a controller you can reconfigure.
The tests restore the previous values, but a power loss during a write can
leave a partial record.

### 5. Run physical interaction tests

Enable the relevant flags and follow the prompts printed by the test:

```env
GOLINKER_TEST_BUTTONS=true
GOLINKER_TEST_STICKS=true
GOLINKER_TEST_TRIGGERS=true
GOLINKER_TEST_GYROMOTION=true
GOLINKER_REQUIRE_MOTION=true
```

The test prints which control to move or press and how long it waits. HID and
XInput availability are detected from the connected device; no VID/PID
environment variables are needed.

Hardware tests are skipped unless `GOLINKER_HARDWARE=true`. Unit tests run
without a controller:

```powershell
go test ./...
```

## License

MIT. See [LICENSE](LICENSE).
