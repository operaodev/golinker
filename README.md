# GoLinker

![GoLinker gopher](images/golinker-gopher.png)

**GoLinker** is a reusable, independent Go implementation of the configuration
protocol used by **KeyLinker**-compatible gamepads. It exposes typed protocol
operations while leaving discovery, connection ownership and UI concerns to the
consuming application.

The library is transport-agnostic: it works with BLE, a 2.4G receiver or any
other link as long as the application provides the vendor frames through the
small `Transport` interface.

For the complete protocol/RE reference, see [PROTOCOL.md](PROTOCOL.md).

## Features and KeyLinker equivalents

| KeyLinker screen / function | GoLinker API | Status |
| --- | --- | --- |
| Change Key | `ReadButtonMappings`, `WriteButtonMappings` | Implemented and persistence-tested |
| Joystick range/reverse/exchange | `ReadStickSettings`, `WriteStickSettings` | Implemented; raw curve bytes preserved |
| Joystick processing | `AxisProcessor` | Deadzone, scale, invert, X/Y swap, smoothing and curves |
| Trigger range/exchange | `ReadTriggerSettings`, `WriteTriggerSettings` | Implemented and persistence-tested |
| Trigger processing | `AxisProcessor.ApplyScalar` | Deadzone, scale, curve and smoothing |
| Motors | `ReadMotorConfig`, `WriteMotorConfig`, `Rumble` | Four intensities plus optional host activation |
| Inactivity shutdown | `MotorConfig.ShutdownAfter`, `SetShutdownAfter` | Implemented and persistence-tested |
| Turbo/combo | `ReadTurboSettings`, `WriteTurboSettings` | Implemented and persistence-tested |
| Macro M1–M6/ML/MR | `ReadMacroLayout`, `ReadMacro`, `WriteMacro` | Storage/readback verified; digital buttons, 8-way stick directions and repeat interval |
| Lamplight | `ReadLights`, `WriteLights` | RGB, brightness, speed and breathing/fade |
| Sensor calibration | `EnterSensorCalibration`, `CalibrateGyro` | Mode command and host bias calibration |
| Device info/capabilities | `Info`, `Capabilities` | Implemented |
| Live IMU | `StartSensor`, `SensorFrame` | BLE `0x5C` or HID `0x30`, depending on visible service |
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

### Firmware status

```go
status, err := dev.CheckFirmware(ctx)
if err == nil {
    fmt.Println(status.LatestVersion, status.Updated)
}
```

`CheckFirmware` reads `Info`, queries the KeyLinker product service for the
published firmware and compares versions numerically. `FirmwareStatus.Release`
includes the MD5, product name and download URL. OTA flashing itself is still
documented in `PROTOCOL.md` but is **not implemented** by this library yet.

### Motor activation

`Device.Rumble` requires an optional host implementation:

```go
dev, _ := golinker.Open(ctx, transport, golinker.WithActivator(myRumble))
err := dev.Rumble(ctx, 0.7, 0.7, 800*time.Millisecond)
```

The KeyLinker GATT protocol stores motor intensity but does not expose a
verified "vibrate now" command. The hardware test uses HID or XInput when that
service is visible.

## Hardware behavior and limitations

- **2.4G:** depends on the receiver. The configuration GATT service may coexist
  with an XInput gamepad service; it is not guaranteed.
- **IMU:** only claimed when BLE `0x5C` or HID `0x30` is actually observed. A
  capability bit alone is not treated as proof.
- **Motors:** XInput/HID expose left/right rumble channels; the four firmware
  intensities are grouped as `L+LQ` and `R+RQ`.
- **Lighting:** up to four zones fit in the payload, but the tested G6 V2
  displays a single physical colour group. Fast blink/colour-swap effects are
  firmware-dependent and are not a documented persistent feature.
- **Curves:** stick/trigger raw curve bytes are preserved. The exact mapping to
  KeyLinker graph points is still being decoded.
- **Macro playback:** storage/readback is verified when the firmware answers;
  the check is best-effort and time-bounded. Triggering depends on the physical
  control being bound to the macro slot. Each logical `MacroStep` is a
  hold followed by a neutral release row, so buttons and sticks are released
  between events. Steps can hold buttons, an 8-way left-stick direction, an
  8-way right-stick direction, or any combination. `Macro.Loop` is the repeat
  interval in 5 ms units (12-bit); zero runs the macro once, and a non-zero value
  repeats it after that delay **until the macro control is pressed again**. This
  behavior was confirmed on hardware. The high nibble in `Macro.Flags` is
  preserved, but its remaining bits are not decoded.
- **Gyroscope:** host bias calibration is implemented. Persistent sensitivity
  and radius for the Sensor `220` mapping are not decoded yet.
- **Sensor calibration:** the controller still requires its physical
  confirmation sequence.

## Hardware tests

Hardware validation is a Go integration test, not a CLI.

```text
hardware_windows_test.go
```

The `_windows_test.go` suffix excludes it on other operating systems. It loads
`.env` from the module root. Create `.env` locally (it is gitignored):

```env
GOLINKER_HARDWARE=true
GOLINKER_DEVICE_NAME=G6V2_APP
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

Run normal and hardware tests:

```powershell
go test ./...
go test -run TestHardware -v .
go test -run TestHardwarePersistence -v .
```

With `GOLINKER_ALLOW_WRITES=true` the tests write and restore configuration.
Persistence runs a disconnect/reconnect cycle. Live stick/trigger/gyro tests
require physical movement and `GOLINKER_REQUIRE_MOTION=true` to fail when no
movement is detected.

HID vendor/product IDs are detected from the connected HID collections; XInput
is detected by service availability. No VID/PID environment variables are
needed.

## License

MIT. See [LICENSE](LICENSE).
