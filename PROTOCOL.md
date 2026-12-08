# KeyLinker-Compatible Controller Protocol

[Back to README](README.md)

This document describes the wire protocol implemented by `golinker`. It covers
the stable parts the library relies on and how the Go API maps to them. It is
transport-agnostic: the application owns discovery, pairing and the BLE/HID
connection, while `golinker` builds and parses the configuration frames.

## 1. Transport

Compatible controllers expose a configuration service over GATT:

```text
Service    d7f010e0-660d-46e9-96c3-19c4148bdab5
Write      d7f010e1-660d-46e9-96c3-19c4148bdab5
Notify     d7f010e2-660d-46e9-96c3-19c4148bdab5
```

Some devices expose the alternate service:

```text
Service    00010203-0405-0607-0809-0a0b0c0d1912
Characteristic 00010203-0405-0607-0809-0a0b0c0d2b12
```

A client should:

- Enable notifications before sending the first request.
- Keep one configuration client per device.
- Serialize writes; the protocol correlates responses by sequence number.
- Retry transient discovery/connection failures.
- Request a larger MTU when the platform allows it.

The library does not scan or connect. The application provides an already
subscribed channel through the `Transport` interface.

## 2. Frame format

A plaintext frame is:

```text
[opcode] [len] [seq] [rand] [payload...] [checksum]
   1B       1B    1B    1B       N           1B
```

- `len` is the total frame length: payload length + 5.
- `seq` correlates a response with its request.
- `rand` is a per-frame value. Fixed values are accepted by devices and are
  useful in tests.
- `checksum` is a folding checksum over the bytes before it.

Frames are obfuscated before transmission with a reversible XOR transform that
uses fixed tables. There is no external key or per-session secret. The inverse
transform restores the plaintext notification bytes. The implementation lives
in `internal/protocol/codec.go` and is covered by round-trip tests.

### 2.1 Simple frames

Most requests use a simple frame. The sequence number alternates the high bit:

```text
seq = counter % 128, with bit 7 set on every second frame
```

### 2.2 Packed frames

Some firmware operations use a packed length byte:

```text
len = (lengthTag << 5) | (payloadLength + 5)
seq = (counter % 2) << 7 | (sequenceTag << 3) | (counter % 8)
```

The length tag is three bits. Packed frames do not force bit 7 in `len`.
Configuration writes that need a per-chunk tag use this form.

### 2.3 Responses

Responses arrive on the notification characteristic. The library matches them
by sequence number. A response timeout of a few seconds is sufficient; callers
should keep writes serialized and tolerate unrelated notifications.

## 3. Session

A normal session:

1. The application connects and subscribes to notifications.
2. `0x16 [03 DF A9 01]` performs the handshake.
3. `0x91` reads the device information record.
4. `0xB0 [00 01]` reads the capability block.
5. Typed configuration reads and writes follow.
6. For the live sensor stream, start it with `0x1B [02 DF AB]` and poll with
   `0x1D [05 DF AB 00 0A 00]` while the stream is needed.
7. Stop polling and release notifications before disconnecting.

The application should re-handshake after a reconnect and re-read the
configuration it depends on.

## 4. Device information

`0x91` returns identity data used by the typed `DeviceInfo` model:

- vendor and product identifiers,
- firmware version,
- model flags,
- sensor capability and firmware-generation flags.

The exact byte order is handled by `golinker.ParseDeviceInfo`. Unknown bytes
are preserved in the raw record for diagnostics.

## 5. Configuration operations

The library exposes typed operations. The main wire codes are:

| Area | Read | Write | Notes |
| --- | --- | --- | --- |
| Device info | `0x91` | — | identity and flags |
| Capabilities | `0xB0 [00 01]` | — | feature block |
| Physical keys | `0xB0 [chunk, 03]` | — | ordered key list |
| Button mappings | `0xB6` | `0x36` | output mapping per physical key |
| Stick settings | `0xB1` | `0x31` | center, range, curve and invert |
| Trigger settings | `0xB2` | `0x32` | center, range, curve and invert |
| Motors | `0xB3` | `0x33` | intensity levels and inactivity shutdown |
| Turbo | `0xB0 [chunk, 04]`, `0xB4` | `0x34` | keys and behavior |
| Lighting | `0xB7` | `0x37` | RGB, brightness, speed and breathing |
| Macro layout | `0xB0 [chunk, 05]` | — | physical key order for macros |
| Macros | `0xB5` | `0x35` | steps, timing and slot metadata |
| Live sensor | `0x1B`/`0x1D` | — | `0x1F` notifications |

All typed encoders and decoders live next to their feature file, for example
`button_mapping.go`, `analog_settings.go`, `lighting.go` and `macros.go`.

### 5.1 Chunked records

Reads that return more than one notification use a chunk index:

- The first response starts with the total byte count.
- Following requests include the chunk index in the payload.
- The client continues until it has the advertised number of bytes.
- Writes split the encoded record into fixed-size chunks and advance the chunk
  tag for each write.

The library bounds both the number of chunks and the accepted byte counts.

### 5.2 Key lists

Key lists use a compact run-length encoding:

- A byte with bit 7 clear is a literal key code.
- A byte with bit 7 set encodes a run: the low seven bits hold the repeat count
  minus one, and the next key is the previous key plus one.

Writes send the same representation, with zero meaning "keep the physical key".

## 6. How golinker adapts the protocol

- `Transport` is the only connection boundary. The application writes the
  encrypted frame and delivers notification bytes.
- `Device` owns the protocol session: handshake, sequence numbers, request
  correlation, typed reads/writes and timeouts.
- `Session` builds simple and packed frames, applies sequence/tag rules and
  computes checksums.
- Typed structs model the configuration. Fields that are not decoded are kept
  as raw bytes so a read-modify-write cycle does not discard them.
- `AxisProcessor` applies deadzone, scale, invert, swap, smoothing and curves on
  the host. It does not modify controller state.
- `IsCompatibleService` and `IsCompatible` identify compatible controllers from
  advertised service UUIDs without connecting.
- `RawRequest` is an escape hatch for diagnostics; callers own the opcode and
  payload.

## 7. Limitations

- Stick/trigger curves hold two control points `[x1, y1, x2, y2]` in a
  `0..255` grid. The response runs from `(0,0)` through both points to
  `(255,255)`; `AnalogCurve` exposes them as `First`/`Second` and validator
  helpers.
- Persistent gyro sensitivity and radius for the sensor mapping are not decoded.
- Firmware metadata is read separately from the protocol. OTA flashing is not
  implemented by this library.
- Lighting effects beyond RGB, brightness, speed and breathing are
  firmware-dependent.
- Macro playback depends on the physical control being bound to the macro slot.

## 8. Tests

Unit tests use an in-memory transport and require no hardware:

```bash
go test ./...
```

Hardware validation is described in [README.md](README.md). It is opt-in, loads
`.env` from the module root and never runs unless `GOLINKER_HARDWARE=true`.
