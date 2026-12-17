# AGENTS.md

## Project

Go library (`module github.com/operaodev/golinker`, Go 1.27) implementing the KeyLinker-compatible controller configuration protocol. The root package `golinker` is the public library; there is no CLI or `main`. Implementation files are self-contained in the root directory. `README.md` documents client usage; `PROTOCOL.md` is the wire reference.

## Commands

- Verify: `gofmt -l .` (expect no output), `go vet ./...`, `go test ./...`
- Single test when tests exist: `go test -run TestName .`
- No lint config, task runner, or CI workflows exist.
- Tests must be unit/in-memory tests and must never require a physical controller.

## Architecture

- Feature files in the root own their typed structs, cache, validation, and wire encoders/decoders:
  - `device.go`: `Transport`, `Open`/`Close`, worker command serialization, pending-response correlation, timeouts.
  - `codec.go`: frame format, checksum, XOR obfuscation, `Session` sequencing and packed tags.
  - `compatibility.go`: service/characteristic UUIDs and `IsCompatibleService`/`IsCompatible`.
  - `info.go`: `ReadInfo` (`0x91`), `ReadCapabilities` (`0xB0 [0,1]`), `DeviceInfo`, `Capabilities`.
  - `firmware.go`: background HTTP firmware metadata fetch started by `Open`; `FirmwareDone`, `ReadFirmware`, `RawRequest`.
  - `button_mapping.go`, `joysticks.go`, `triggers.go`, `lighting.go`, `vibration.go`, `turbo.go`, `macros.go`: cached `Read*`, validated `Write*`, and `Reset*` where present.
- `Open(ctx, transport, opts...)` checks compatibility, performs handshake `0x16`, reads info/capabilities and all feature caches, then launches the HTTP firmware lookup in a goroutine. Feature writes run through the single worker and are serialized.
- `Transport` (`Write`/`Notifications`/`ServiceUUIDs`) is the only connection boundary; the library never scans or connects.
- `AnalogCurve` in `triggers.go` is shared by triggers and joysticks: `[x1,y1,x2,y2]` ordered points; presets are `AnalogCurveDefault/Quick/Slow/Smooth/Fine`, and custom ordered curves are validated by `Valid()`.
- `Vibration` uses clamped `Motor.Percent` (`0..1`) and models inactivity shutdown with `ShutdownAfter` (`5ms` units) and `ShutdownInfinite`.
- `Macros` validates accepted buttons (ABXY, D-pad with at most one vertical + one horizontal, L/R 1-3, Plus/Minus), one stick direction per side, durations/pauses (`>=20ms`, 5ms multiples), filters empty steps, limits to 8 active steps / 16 wire rows, and writes chunked packed frames with 150ms settle gaps. Slots 0..3 map to A/B/X/Y; `ResetMacros` sets those to emit their button and empties extra slots.
- Conventions: return copies of cached state, preserve undecoded raw bytes/flag bits on write, validate against firmware-reported counts/layouts, and keep HID/IMU calibration and host axis processing outside the library.
