# golinker

`golinker` is a reusable, clean-room Go library for the configuration protocol
used by **KeyLinker**-compatible gamepads. It exposes typed protocol operations
only; discovering, connecting and closing the BLE/2.4G/HID link belongs to the
consuming application.

```go
transport := myApp.ConnectedKeyLinkerTransport() // already subscribed
dev, err := golinker.Open(ctx, transport)
if err != nil {
    return err
}
defer dev.Close()

info, _ := dev.Info(ctx)
caps, _ := dev.Capabilities(ctx)
lights, _ := dev.ReadLights(ctx)
motors, _ := dev.ReadMotorConfig(ctx)
macros, _ := dev.ReadMacroRaw(ctx, 0)
```

`Transport` is deliberately small:

```go
type Transport interface {
    Write(ctx context.Context, encryptedFrame []byte) error
    Notifications() <-chan []byte
}
```

The application owns connection lifetime; `Device.Close` stops the protocol
session but does not close the transport. 2.4G works only if the receiver
exposes the same vendor frame channel; the G6 V2 dongle normally does not.

## Implemented and hardware-tested

Verified on a KeyLinker-compatible controller (`VID 1006`, `PID 2013`,
firmware `1.13`):

- frame codec, checksum, encryption and handshake;
- device identity and capability bitfields;
- lighting read/write (`0xB7`/`0x37`) with exact restore;
- motor intensity read/write (`0xB3`/`0x33`) with exact restore;
- on-device host macro read/write (`0xB5`/`0x35`);
- HID gamepad report `0x30` when that service/report is present: buttons,
  accelerometer, gyroscope and host-side gyro bias calibration;
- optional motor activation through a `MotorActivation` implementation.

`Device.Rumble` only works when the application supplies `WithActivator(...)`.
The hardware test uses a HID gamepad output report (`0x10`) or a visible
XInput service for the actual pulse; the KeyLinker GATT protocol stores
intensity but does not itself expose a verified "vibrate now" command.

On hardware, writing all four intensities from `200` down to `0` changed the
perceived strength of the HID pulse, and turning off both motors of a side
(`L+LQ` or `R+RQ`) visibly reduced the vibration. A four-motor controller still
has only left/right HID rumble channels: turning off just one motor of a pair
leaves its companion active, so individual LQ/RQ isolation cannot be proven
through the standard `0x10` report alone.

`AxisProcessor` provides shared host-side processing for joysticks, triggers
and gyroscope: deadzone (axial/radial), rescale, scale, inversion, X/Y swap,
curve and time-based smoothing. These transforms are application-side and are
not written to the controller.

```go
stickAxis := golinker.NewAxisProcessor(golinker.AxisConfig{
    Deadzone: 0.08, DeadzoneMode: golinker.DeadzoneRadial, Rescale: true,
    Invert: [3]bool{false, true, false}, Smoothing: 30 * time.Millisecond,
})
triggerAxis := golinker.NewAxisProcessor(golinker.AxisConfig{
    Deadzone: 0.02, DeadzoneMode: golinker.DeadzoneAxial, Rescale: true,
})
left := stickAxis.Apply2D(golinker.Vector2{X: rawX, Y: rawY})
trigger := triggerAxis.ApplyScalar(rawTrigger)
```

Persistent stick settings (`0xB1`/`0x31`) and trigger settings (`0xB2`/`0x32`)
are exposed as raw-preserving typed structures. On the tested controller both
were written, survived a disconnect/reconnect, and were restored successfully.

Also implemented and verified across a fresh BLE connection:

- Change Key mappings (`0xB0[0,3]` + `0xB6`, write `0x36`);
- turbo/combo (`0xB0[0,4]` + `0xB4`, write `0x34`);
- inactivity shutdown time, stored in the four motor off-time bytes.

`ReadButtonMappings` exposes the 16-entry physical→output table, so the Sensor
key (`220`) can now be assigned as an output. `ReadTurboSettings` exposes the
supported keys and manual/automatic modes; speed and unknown bytes are
preserved. `MotorConfig.ShutdownAfter` / `SetShutdownAfter` implement the
1..30 minute / infinite shutdown field.

`EnterSensorCalibration` sends the same command as the app's Sensor
Calibration button. The physical confirmation sequence must still be completed
on the controller, and persistent calibration storage has not been proven.

`AxisConfig.Points` implements arbitrary piecewise-linear custom response
curves in the host processor, in addition to the exponent curve. The raw
four-byte stick/trigger curve fields are preserved, but their mapping to the
KeyLinker graph control points is not decoded yet.

Modes are not inferred from a console name. Use `-tests services` to inspect
what is actually visible: KeyLinker GATT, HID report IDs, IMU source and XInput.
An IMU is only claimed when the HID `0x30` report or the BLE `0x5C` stream is
actually observed; the capability block alone is not treated as proof.

Lighting payloads can carry up to four RGB zones, and `WriteLights` accepts
them. The tested G6 V2 advertises one zone (`light_zones=1`) but nevertheless
accepted and echoed a four-zone write; physically it still displayed a single
colour group. Do not assume that echoed hidden zones are independently visible.

KeyLinker 3.73's lighting payload exposes RGB, brightness, a speed value and a
breathing/fade bit:

- `Data4`: low eight speed bits.
- `Data5` bits 4..6: high three speed bits.
- `Data5` bit 7: breathing/fade.

No persistent "alternate colours" or named pulse-effect selector was found.
Host-side colour animation is possible by repeatedly writing lights, but it
runs only while the application is connected; it is not stored in the
controller.

On the tested firmware, speeds `0`, `128` and `2047` all produced a slow fade
rather than a distinct fast blink. The speed field is encoded correctly, but
this unit apparently does not map it to a fast pulse/blink animation. Treat
blink/colour-swap as firmware-specific until a capture from a vendor UI proves
otherwise.

Host macros use a controller-specific ordered key-column layout.
`ReadMacroLayout` obtains it from the controller with `0xB0 [0,5]` and decodes
the firmware's run-length table; the hardware test uses `-macro-layout auto`.
`ReadMacroRaw`/`WriteMacroRaw` remain available for diagnostics, and
`ReadMacro`/`WriteMacro` also accept an explicit `MacroLayout`.

On the tested G6 V2 the layout is 18 columns:
`0x12,0x13,DPAD_DOWN,DPAD_UP,DPAD_RIGHT,DPAD_LEFT,A,B,X,Y,LB,RB,LT,RT,L3,R3,0x5D,0x5E`.

Macro storage and readback were verified on hardware. End-to-end playback could
not be certified on the tested unit because the button used as "M1" emits `A`
by itself (confirmed with an empty macro), so it is not currently bound to the
host-macro trigger. Bind a physical control to the M1 output in KeyLinker, then
rerun the macro test.

## Hardware test

```powershell
go build -o bin\golinker-hwtest.exe .\cmd\golinker-hwtest
.\bin\golinker-hwtest.exe -scan
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests info,sensor
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests lights,motors -yes
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests services
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests info,lights,motors -yes -no-hid
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests analog -yes
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests persist -yes
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests lights4 -yes
.\bin\golinker-hwtest.exe -address 98:B6:xx:xx:xx:xx -tests macros -macro-slot 0 -yes -macro-layout auto
```

When a 2.4G receiver enumerates as an XInput input service while the
`G6V2_APP` BLE configuration service remains available, the hardware test uses
XInput automatically for vibration. `-no-hid` avoids opening the HID gamepad
collection when both services are visible. On the tested receiver this worked:
configuration, red LED changes, the 200→0 intensity sweep and paired motor
shutdowns all took effect over 2.4G. Decision logic is based on visible
services/report IDs, not on a console-family label.

Physical LED/vibration checks are visible to the operator. The macro test asks
for the macro trigger to be pressed while it reads HID button reports; changes
are restored even when a check fails.

`go test ./...` is offline and never touches hardware.

---

# KeyLinker BLE Protocol — Reverse-Engineering Notes

> Historical note: mode names below (Xbox, Switch, Touch, etc.) describe
> observed firmware identities. The library and hardware test do **not** use
> those labels to decide functionality; they inspect visible GATT services,
> HID report IDs, IMU streams and XInput availability instead.

This document is the working reference for `golinker`, a clean-room Go
implementation of the BLE protocol used by the **KeyLinker** Android app
(`com.pulsenet.inputset`, ShenZhen ZhiXu Technology).

It is based on:

- Static analysis of KeyLinker **3.73** (jadx 1.5.7).
- The existing JavaScript codec in `../keylinker-protocol/`.
- Hardware probing on a **Machenike G6 V2** (`ZXD2320`, reported VID/PID
  `0x1006/0x2013`).
- Windows Bluetooth/GATT/HID captures and OTA file analysis.

> Status: the frame codec, encryption, device information and the live sensor
> report are verified against hardware. Some host-configuration payloads
> (lighting, motors, some macro blocks) are only partially mapped. Everything
> marked **TODO** needs a fresh capture or more disassembly before it is relied
> on.

> Legal/safety: this is interoperability work on hardware you own. Do not use it
> to attack other people's devices. Do not flash modified firmware; see the OTA
> section for the bricking risks.

---

## 1. TL;DR

A KeyLinker-compatible controller is configured over a vendor BLE GATT service:

```
Service    d7f010e0-660d-46e9-96c3-19c4148bdab5
Write      d7f010e1-660d-46e9-96c3-19c4148bdab5
Notify     d7f010e2-660d-46e9-96c3-19c4148bdab5
```

Every request is a small binary frame:

```
[opcode] [len] [seq] [rand] [payload...] [checksum]
```

The frame is XOR/table-encrypted before being written, and notifications are
decrypted with the inverse routine. There is no external key; all tables are
constants from the APK.

Typical session:

1. Connect, subscribe to notifications.
2. `0x16 [03 DF A9 01]` — handshake.
3. Read device info: `0x91` (code 145), response opcode `0x19`.
4. Read/write configuration codes (buttons, macros, lights, motors, ...).
5. For the live sensor: `0x1B [02 DF AB]`, then poll `0x1D [05 DF AB 00 0A 00]`
   every 750 ms. In Touch mode the device emits `0x1F` frames with marker
   `0x5C` and six little-endian `int16` values (accelerometer + gyroscope).

Modes matter:

| Mode | Gamepad to PC | Raw gyro | App BLE channel |
|---|---|---|---|
| APP / Touch | no (vendor HID/touch) | **yes**, `0x1F/0x5C` | yes |
| PC / Xbox | **yes** (XInput) | no | yes, config + button reports |
| 2.4G dongle | yes (XInput) | no | normally unavailable |
| Switch / Pro Controller | HID gamepad, not XInput | HID `0x30` if host enables IMU | yes, but no `0x5C` |

---

## 2. Device identities and modes

The G6 V2 exposes several Bluetooth identities derived from one base address.
Observed addresses differ only in the last byte before the base:

| Suffix | Windows name | Role |
|---|---|---|
| `E9` | `Pro Controller` | Switch/Pro Controller HID |
| `EA` | `Xbox Wireless Controller` | Xbox/XInput profile |
| `EC` | `G6 V2_Touch` | Touch/vendor HID |
| `ED` | `G6V2_APP` | KeyLinker vendor BLE (configuration + telemetry) |

The mode switch/firmware determines which profiles are active. The vendor BLE
identity can coexist with the Xbox/Touch/Pro Controller identities: the app
channel remains usable for configuration while the controller is a gamepad.
This does **not** make the raw IMU available in Xbox mode; the firmware only
emits the `0x5C` sensor report in Touch/APP mode.

A 2.4G dongle normally occupies the radio and the vendor BLE channel is not
available.

---

## 3. BLE transport

### 3.1 Primary configuration channel

| Role | UUID |
|---|---|
| Service | `d7f010e0-660d-46e9-96c3-19c4148bdab5` |
| Write | `d7f010e1-660d-46e9-96c3-19c4148bdab5` |
| Notify | `d7f010e2-660d-46e9-96c3-19c4148bdab5` |
| CCCD | `00002902-0000-1000-8000-00805f9b34fb` |

- The app requests MTU 517 and enables notifications on `e2`.
- Each frame is encrypted and written whole to `e1`.
- Notifications are decrypted and matched to requests by `seq`.

### 3.2 Secondary channel

| Role | UUID |
|---|---|
| Service | `00010203-0405-0607-0809-0a0b0c0d1912` |
| Characteristic | `00010203-0405-0607-0809-0a0b0c0d2b12` |

Some devices expose this instead of the `d7f010e0` service. A robust client
should try the primary service first and fall back to this channel.

### 3.3 OTA channels

- `0000ff12-...` service, notify `0000ff14-...`, write `0000ff15-...`.
- `2de516f1-50f5-45d5-a1b2-c3565de543ae` service with `...f2`, `...f3` notify
  and `...f4` write.

OTA is separate from configuration and is documented in §14.

### 3.4 Practical BLE notes

- Only one GATT client should own the characteristics. Close KeyLinker on the
  phone, browser tabs and other probes before connecting.
- Windows may cache the GATT database; use uncached service/characteristic
  discovery when possible and retry on transient failures.
- Web Bluetooth requires a secure context (`https://` or `http://localhost`).
- Writes may need write-with-response; fall back to write-without-response only
  if the characteristic does not support responses.
- After changing modes, the first connection attempt can fail; retry after a
  short delay.

---

## 4. Frame format

### 4.1 General shape

```
plaintext:  [opcode] [len] [seq] [rand] [payload...] [checksum]
               1B      1B    1B    1B       N           1B
on air:     encrypt(plaintext)
```

- `checksum` is a folding checksum over a 256-byte S-box:
  ```text
  v = 0
  for b in bytes_before_checksum:
      v = SBOX[(v ^ b) & 0xFF]
  ```
- `len` and `seq` depend on the frame variant.
- `rand` is a per-frame random byte in the app; the device tolerates fixed
  values (useful for reproducible tests).

### 4.2 Header variants

**a) Simple** — most commands:

```
len = payload.length + 5
seq = K()
```

`K()` is a counter (`f2741b`); for `i = ++counter`:

```text
seq = (i % 2 == 0) ? (i % 128) + 128 : i % 128
```

**b) Block** — bulk transfers (`V`, `X`, `Z`, `i0`, `j0`, `h0`, `v0`, `t0`,
`k0`, `l0`, `o0`, `n0`, `p0`, `q0`, `s0`, `r0`, `W`, `u0`, `x0`):

```text
len = 0x80 | ((block & 3) << 5) | ((payload.length + 5) & 0x1F)
seq = ((c % 2) << 7) | (((block >> 2) & 0xF) << 3) | (c % 8)
```

where `block` is the transfer block index and `c` the session counter.

**c) Packed** — `o0`, `n0`, `p0`, `q0`, `k0`, `l0`, and `m0`:

```text
len = ((tag & 7) << 5) | (payload.length + 5)
seq = ((c % 2) << 7) | (tag4 << 3) | (c % 8)
```

`tag` cycles `7,6,5,...,0`; `m0` uses the macro slot as the length tag and the
chunk index as `tag4`. Do **not** force bit 7 here: the earlier JS note was
wrong, and the hardware ignores macro writes encoded that way. The app's
`p()`/`r()` only concatenate the three-bit tag and five-bit length.

**d) Special sequence** — `f()`:

```text
seq = parseInt((c%2) + bin(i5,4).substring(3,7) + bin(i5,4).substring(0,3), 2)
```

A `D()` variant uses the same idea and is selected when `j0.f2777j` is set.

### 4.3 Encryption

`util/e.java h()` encrypts; `g()` decrypts. Tables:

- `f2745f` — 256-byte S-box (checksum).
- `f2746g` — 15-byte XOR table (`K4`).
- `f2747h` — 40 bytes, two 20-byte blocks (`K5`).

Encryption (all arithmetic mod 256):

```text
b2 = in[2]; b3 = in[3]; s = b2 + b3
out[0] = in[0] ^ (s - 154)
out[1] = in[1] ^ (s + 155)
out[2] = (b2 - 173) ^ b3
out[3] = (b3 + 191) ^ 219
for i = 4 .. n-2:
    out[i] = in[i] ^ (s - K4[i-4])
out[n-1] = in[n-1]
off = (out[3] & 2) * 10          // 0 or 20
for i = 0 .. n-1:
    out[i] ^= K5[off + i]
```

Decryption reverses the process: XOR with the selected `K5` block, reconstruct
`b3`, `b2`, `s`, undo the header, then XOR the payload. There is no state or
external key; the transform is fully reversible. The JavaScript codec
(`../keylinker-protocol/lib/keylinker.js`) is the canonical implementation and
has been round-tripped over thousands of frames.

### 4.4 Frame examples

Handshake (plaintext):

```
16 09 01 42 03 DF A9 01 <checksum>
```

Start test stream (`g0()`):

```
1B 08 82 42 02 DF AB <checksum>
```

Poll (`f0(0)`):

```
1D 0B 03 42 05 DF AB 00 0A 00 <checksum>
```

Read device info (code 145, empty payload):

```
91 05 01 42 <checksum>
```

Live sensor notification (decrypted):

```
1F 14 B0 A7 0E 00 5C 36 EF 4B 13 B5 1A 06 00 FD FF 01 00 94
```

`len = 0x14` (20 bytes). Payload is 15 bytes. See §12.

---

## 5. Session and command flow

1. Connect and subscribe to notifications.
2. Send handshake: opcode `0x16`, payload `[03 DF A9 01]`. The device replies
   with `0x19` carrying `[02 DF AA]`.
3. Optionally send `0x16 [03 DF A9 02]` (`G()`); the exact purpose is unclear,
   but the app uses both handshake variants in some flows.
4. Ping/read: `0x91` with an empty payload reads code 145 (device info).
5. Requests and responses:
   - Requests use their own opcode (often the configuration code number).
   - Responses are opcode `0x19`; `seq` echoes the request.
   - The app maps `seq -> requested code` and stores the response payload in a
     `CodeBean`.
6. Polling: in test/live flows the app sends `f0(0)` (`0x1D [05 DF AB 00 0A 00]`)
   every ~750 ms.
7. Disconnect or mode change: stop polling, release notifications, close the
   GATT connection. Retry with backoff on transient errors.

A robust client should:

- Correlate responses by `seq` with a timeout (2 s is a reasonable default).
- Ignore unexpected `0x19` frames instead of treating them as errors.
- Serialize writes (one in flight at a time) and queue frames.
- Reconnect and re-handshake after a disconnect; configuration state may need
  to be re-read.

---

## 6. Device information (code 145)

Request:

```
opcode 0x91
payload []
```

Response (`0x19`):

```
payload = [07, vidHi, vidLo, pidHi, pidLo, verMajor, verMinor, flags]
```

Interpretation (matching `b1.S0()`):

- `vid` = hex of `vidHi` + `vidLo` (e.g. `10 06` -> `"1006"`).
- `pid` = hex of `pidHi` + `pidLo` (e.g. `20 13` -> `"2013"`).
- Firmware version = `hex(verMajor) + "." + hex(verMinor)` (e.g. `01 13` ->
  `"1.13"`).
- `flags` is an 8-bit MSB-first string:
  - bits 4–7: model number,
  - bit 3: sensor/gyro capability,
  - bits 0–2: `new_2_ver` behavior.

Example from a G6 V2:

```
payload = 07 10 06 20 13 01 13 52
VID=1006  PID=2013  version=1.13  model=2  sensor=1  new_2_ver=2
```

Code 147 is a larger firmware/hash/info record read in chunks. The OTA flow
accumulates it into 16+ bytes and compares it with a field in the firmware
container (see §14). The exact record layout is still **TODO**.

### 6.1 Configuration codes

The app reads configuration "codes" (small records) by sending a frame whose
opcode is the code number and whose payload is empty or an index. The response
is `0x19`; the app stores the payload in `CodeBean`.

Observed code numbers and roles:

| Code | Role / notes |
|---|---|
| 145 | device info (verified) |
| 147 | firmware/hash info, multi-block (partially known) |
| 152 | rocker/axis-related config |
| 154 | trigger-related config |
| 164–168 | host settings block |
| 176–183 | host settings block |
| 49–55 | other host settings |
| 177, 178 | live/test caches used by the app |

The exact field layout inside each code is **TODO**. The app's `b1.java` stores
them in `CodeBean` objects and `HostUpCloudBean` defines the high-level model
(see §8). Read a code first, modify one field, write it back, and compare with a
capture.

---

## 7. Configuration model

### 7.1 Button mapping (`ButtonBean`)

A physical button is mapped to up to two simultaneous key codes:

- `buttonOne`, `buttonTwo` — codes from the key table (§9), `0` = none.
- `x`, `y` — touchscreen coordinates (0–1200 × 0–2200) for Touch mapping.
- `sensitivity`, `radius` — for stick/touch ranges.
- `hasTooble`, `toobleKeepTime`, `toobleIntervalTime` — turbo.
- `hasPressGun`, `press_intensity`, `press_frequency` — rapid-fire/aim assist.
- `hasSlideScreen`, `waitTime1`, `durationTime1`, `waitTime2`, `durationTime2`,
  `buttonTwoX/Y`, `isSlideRepeat`, `isSlideSynchronization` — swipe gestures.
- `isHasMacro`, `isRepeatMacro`, `isSynchronizationMacro`,
  `isReleaseTiggerMacro`, `macroBeanArrayList` — macro (see §10).
- `buttonOne/Two` are sent together in the 5-byte mapping record
  (`getButtonByteData()`), so a chord is a single HID/BLE report.

A button can be a chord of two existing key codes. There is no field for a new
"virtual" key: every output must be a code the firmware already understands.

### 7.2 Host configuration model

The app's cloud/JSON model (`HostUpCloudBean`) mirrors the on-device settings:

- `rock` — L3D/R3D and stick swap.
- `trigger` — trigger ranges.
- `moter` (`MotorBean`) — `L`, `R`, `LQ`, `RQ`, `offtime`.
- `tooble` — turbo data.
- `light` (`LightBean`) — four lights, each a list of parameters.
- `macro` (`MacroBean`) — M1–M6, ML, MR, `loop_time`, `macro_loop`.
- `changeKey` — remapping pairs.

`HostMenuBean` exposes the capability bits for each menu (rockers, triggers,
motors, turbo, macro, lighting, EQ, NFC, other) and the per-item data. The
capability bitmask in `iArr` is what determines which features the device
supports.

The exact BLE wire encoding of these host settings is **TODO**. The commands
are in the `0x90..0xB7` family, often with `[i]` or `[i, j]` payloads; the app
calls them from `b1.java` with code IDs. Capture a single UI change and diff the
frames to map a field.

---

## 8. Lighting

### 8.1 App-level model

`HostMenuBean.LightingDataBean` has:

- `lighting_No` — light index (1–4).
- `lighting_r`, `lighting_g`, `lighting_b` — RGB values.
- `lighting_light` — brightness.
- `lighting_speed` — effect speed.
- `lighting_data4`, `lighting_data5` — unknown/effect flags (breathing, mode).

`HostUpCloudBean.LightBean` stores four lists (`light_1`..`light_4`), one per
light. The UI also has a "breathing" checkbox and a speed slider.

### 8.2 BLE encoding

The app writes lighting through the host configuration path. The exact code
IDs and payload layout are **TODO**; likely candidates are the host settings
codes listed in §6.1 and the `0x90..0xB7` commands with one/two-byte payloads.

Method to close it:

1. Connect and read/backup the current host config.
2. Change exactly one field (e.g. red from 0 to 255) and save.
3. Capture the encrypted notifications/writes, decrypt, and diff.
4. Correlate the changed bytes with the `LightingDataBean` fields.
5. Verify by writing the same frame back and observing the LED.

Do not spam lighting writes; some firmwares reset the LED controller if writes
arrive too quickly.

---

## 9. Vibration / motors

### 9.1 App-level model

`HostUpCloudBean.MotorBean`:

- `L`, `R` — left/right motor intensity.
- `LQ`, `RQ` — "shock"/rumble intensity per motor.
- `offtime` — pause between effects.

`HostMenuBean` carries motor capability bits 1–4 (left top, left bottom, right
top, right bottom). The host UI has two motor blocks, each with intensity and
shock seekbars plus add/reduce buttons.

### 9.2 BLE encoding

The motor settings are part of the host configuration; the exact code IDs and
payload bytes are **TODO**. Use the same capture/diff method as lighting.

### 9.3 Mode differences

- Xbox/PC mode uses conventional ERM rumble and is usually the strongest.
- Switch/Pro Controller mode uses HD-rumble-style packets and is often weaker
  on third-party controllers.
- Steam's "Rumble Intensity" setting may or may not apply to a third-party
  Switch Pro; the firmware can cap it.
- KeyLinker's motor settings are the most direct way to change the firmware's
  output level.
- Limit continuous rumble to avoid overheating the motors.

---

## 10. Macros

There are two independent macro systems.

### 10.1 Mapping macro (client-side, per physical button)

Stored in `ButtonBean.macroBeanArrayList` (`MacroBean`):

- `button_one`, `button_two` — copied from the physical button for every step.
- `buttonX`, `buttonY` — touch coordinates for the step.
- `waitTime`, `durationTime` — timing in 15 ms units (0 is encoded as 4).
- `isMacroRepeat`, `has_bond_left_rock`, `has_bond_right_rock` — per-step flags.
- `isSingleButton` — whether the source mapping was a single button.

Maximum 16 steps (`Q.size() < 16`). All steps reuse the button's own key
code(s); the macro is a timed sequence of that action, not an arbitrary
sequence of different keys.

Serialization:

- `getMacroData0to13(i)` returns 13 bytes:
  - flags byte: `hasMacro`, `repeat`, `synchronization`, and the size bits;
  - `waitTime`, `durationTime` (first step);
  - four bytes of repeat flags for up to 16 steps;
  - four bytes of left/right-stick bond flags.
- `getMacroPointXY(i)` returns 5 bytes per step:
  - `waitTime`, `durationTime`,
  - 12-bit X and 12-bit Y packed into 3 bytes.
- `getMacroData5()` returns the size (4 bits) plus the release-trigger flag.

Transfer uses opcode `0x27` with the `r0`/`s0`/`t0` block helpers. The exact
block framing is in `s1/c.java`/`b1.f1()`; capture one macro write to confirm
the block indices.

### 10.2 On-device host macros (M1–M8)

The controller can store eight macros: `M1`–`M6`, `ML`, `MR` (left/right
paddle). Availability comes from the `iArr[5]` capability byte:

| Bit | Macro |
|---|---|
| 7 | M1 |
| 6 | M2 |
| 5 | M3 |
| 4 | M4 |
| 3 | M5 |
| 2 | M6 |
| 1 | ML |
| 0 | MR |

Each macro is a grid of steps:

- header cell: `stepTime` (minimum 20 in the app),
- one cell per supported key: `keyNo` plus a direction (0–7) for stick/D-pad
  combinations.

The app writes the macro table with opcode `0x27` blocks; `HostUpCloudBean`
stores each macro as a list of step lists, plus `loop_time` and `macro_loop`.
Macros cannot contain other macros: every step is a key code the firmware
supports.

### 10.3 Sensor + macro

The "Sensor" function is a special output code (`220`) used as a second key.
The firmware consumes it and applies gyro to the right stick; it is not a macro
step and cannot be nested into a macro.

---

## 11. Key/button codes

Codes come from `util/c.java` (`f2733a`). The complete table is in
`../keylinker-protocol/lib/keylinker.js` (`KL.KEYS`) and in
`../keylinker_tables.json`. Summary:

| Range | Meaning |
|---|---|
| `0x01–0x04` | A, B, X, Y |
| `0x05–0x08` | LB, RB, LT, RT |
| `0x09–0x0C` | SELECT, START, L3, R3 |
| `0x0D–0x10` | D-pad down/up/right/left |
| `0x11` | HOME |
| `0x12–0x13` | L3D/R3D |
| `0x14–0x17` | L4, R4, L5, R5 |
| `0x18–0x1B` | ML, MR, MC, M |
| `0x1C–0x27` | F1–F12 |
| `0x28–0x31` | 1–9, 0 |
| `0x32–0x3B` | QWERTYUIOP |
| `0x3C–0x44` | ASDFGHJKL |
| `0x45–0x4B` | ZXCVBNM |
| `0x4C–0x56` | ESC, TAB, CAPS, LSHIFT, LCTRL, LALT, SPACE, RALT, RCTRL, RSHIFT, LENTER |
| `0x57–0x5A` | arrows |
| `0x5B` | RENTER |
| `0x5F–0x6C` | CAP, TOOUBLE, ML2/MR2, MODLE, FN, SL/SR, M1–M6 |
| `220` (`0xDC`) | sensor/gyro modifier |
| `2048` | null key icon |

Some modes swap `0x18 ↔ 0x92`, `0x19 ↔ 0x93`, `0x1B ↔ 0x9B`.

---

## 12. Gyroscope / sensor

### 12.1 Capability and mapping

- The sensor capability bit is in device info `flags` (§6).
- The "Sensor" output code is `220`. It is usually assigned as `buttonTwo`:
  while the mapped button is held, the firmware uses the gyro as an aiming
  input (internally it drives the right stick in PC mode or the touch mapping
  in Touch mode).
- Sensitivity and radius are part of the button mapping.

### 12.2 Live sensor report over BLE (Touch/APP mode)

In Touch mode, after starting the test stream, the controller emits opcode
`0x1F` frames whose payload has marker `0x5C`:

```
frame:   1F 14 <seq> <rand> 0E 00 5C <12 bytes> <checksum>
payload: [0E] [00] [5C] [axLo axHi ayLo ayHi azLo azHi gxLo gxHi gyLo gyHi gzLo gzHi]
```

- Frame length 20, payload length 15.
- `payload[0] = 0x0E` (length - 1), `payload[1] = 0x00`.
- `payload[2] = 0x5C` identifies the IMU report.
- Six little-endian signed 16-bit values at frame indices 7..18
  (`payload[3..14]`): accelerometer X, Y, Z, then gyroscope X, Y, Z.
- The first three values sit around ±4000 at rest (gravity); the last three
  are near 0 at rest. Example capture:

```
frame:  1F 14 B0 A7 0E 00 5C 36 EF 4B 13 B5 1A 06 00 FD FF 01 00 94
values: accel=(-4298, 4939, 6837)  gyro=(6, -3, 1)
```

Start/stream sequence that works on a G6 V2 (Touch mode):

```
F   0x16 [03 DF A9 01]                 handshake
g0  0x1B [02 DF AB]                    start test/stream
poll 0x1D [05 DF AB 00 0A 00]          every 750 ms
```

Related commands observed:

| Command | Opcode | Payload | Observed effect |
|---|---|---|---|
| `d0()` | `0x1D` | `[03 DF AB 10]` | sensor-test mode / button reports |
| `e0(x)` | `0x1B` | `[03 DF AB x]` | variant of the test stream |
| `O()` | `0x1C` | `[02 DF AC]` | host/test mode |
| `N()` | `0x1E` | `[02 DF AC]` | related host command |

Mode behavior observed on a G6 V2:

- **Touch/APP**: `0x1F/0x5C` sensor frames at roughly 50 Hz.
- **PC/Xbox**: the app BLE channel is present, and `0x1F` button/axis frames
  arrive, but **no `0x5C` sensor frames** were observed.
- **Switch/Pro Controller**: the app BLE channel is present but no `0x5C`;
  the IMU is exposed through HID report `0x30` instead (see §12.3).
- **2.4G**: the vendor BLE channel is normally unavailable.

Button/axis reports (`0x1F` without `0x5C`) are event-like payloads of varying
length (3–13 bytes). They are used by the app's button test; the exact event
format is still **TODO**.

### 12.3 Pro Controller HID (Switch mode)

A Switch Pro Controller (or a clone in that mode) exposes a HID input report:

- Report ID `0x30`, 49 bytes (Windows APIs may return a 362-byte buffer with
  padding).
- Accelerometer at bytes 13–18 (three `int16` LE).
- Gyroscope at bytes 19–24 (three `int16` LE).
- The first IMU sample is enough for most tools.
- Report ID `0x3F` is a simple HID report (buttons/sticks) **without IMU**.

The IMU report must be enabled by the host. Steam Input does this when the
active layout uses the gyro. If the layout does not reference gyro, Steam tells
the firmware to disable the IMU. A Steam "Desktop Layout" with a gyro binding
(Always On, or a button) keeps `0x30` active in the background; this has been
verified to survive window switches.

Attempts to send the Nintendo init subcommands from a normal Windows HID
handle may fail with "invalid parameter" (the output report is not exposed);
in that case, let Steam/BetterJoy/an emulator initialize the controller.

Minimal C# read (HidSharp):

```csharp
var dev = DeviceList.Local.GetHidDevices(0x057E, 0x2009).First();
using var stream = dev.Open();
stream.ReadTimeout = 1500;
var buf = new byte[dev.GetMaxInputReportLength()];
int n = stream.Read(buf, 0, buf.Length);
if (n >= 25 && buf[0] == 0x30) {
    short gx = (short)(buf[19] | (buf[20] << 8));
    short gy = (short)(buf[21] | (buf[22] << 8));
    short gz = (short)(buf[23] | (buf[24] << 8));
}
```

Calibration: keep the controller still for a few seconds; gyro zero can drift
with temperature. Most tools implement a bias/zero offset.

---

## 13. Modes and profile switching

Relevant commands:

| Method | Opcode | Payload | Meaning |
|---|---|---|---|
| `c0(profile)` | `0x1D` | `[1..8]` | select profile |
| `f0(mode)` | `0x1D` | `[5 DF AB 00 0A mode]` | poll/mode tick (0/4/6/7 used) |
| `f(str, i)` | `0x1D` | `[3 DF AB value]` | set model/serial-related value |
| `j(mode)` | `0x97` | `[2, 4, mode]` | mode change |
| `O()` | `0x1C` | `[2 DF AC]` | end of host block / host mode |
| `e0(x)` | `0x1B` | `[3 DF AB x]` | host/test mode variant |

The app uses `c0`/`f0` for profile selection and periodic polling, and `j` for
mode changes. A mode switch may disconnect or re-enumerate the HID profile;
reconnect and re-read device info afterwards.

`new_2_ver` (device info flags) controls which code paths the app uses for
configuration; treat it as a firmware-generation flag and test both branches.

---

## 14. OTA / firmware update

### 14.1 Update API

The app queries:

```text
GET http://gpcloud.smart-one.cn/gamepad/public/index.php?s=api/version
    &vid=<4 hex>&pid=<4 hex>&version=<current firmware>&ip=<public ip>
    &mac=<device mac>&time=<unix seconds>&phone=<build brand>
```

Response (JSON):

```json
{
  "code": 200,
  "data": {
    "version": "1.05",
    "vid": "1006",
    "pid": "2013",
    "mdf": "c0ae2dcf09ab6fc4cffb320b790a10fd",
    "product_name": "ZXD2320",
    "download_url": "https://.../file.fot",
    "file_name": "....fot",
    "file_display_name": "Fw-...-<md5>.fot",
    "is_debug": 0,
    "logo_url": "",
    "photo_url": ""
  },
  "msg": ""
}
```

- `mdf` is the **MD5** of the downloaded file. The app checks it before
  flashing.
- The API is HTTP (not HTTPS) and the download URL comes from the response.
- A wrong/unknown vid/pid returns `404`; a device already newer than the
  server image returns `200` with no download URL.
- Observed official image for a G6 V2: version `1.05`, 373,760 bytes, MD5
  `c0ae2dcf09ab6fc4cffb320b790a10fd`. An installed `1.13` device was newer, so
  the server offered no update.

### 14.2 Container format

The `.fot` file is a tagged container:

- `FOT\0` magic at offset 0.
- `u32` size at 4 (file size - 8).
- `u32 0x44` at 0x0C.
- `INFO` magic `C9 CE C6 CF` at 0x54 (the bytes read as "INFO" when the high
  bit is stripped).
- Length `0x30` at 0x58, then `EPIC`, version, and hash-like fields.
- `DEV\0` (`C4 C5 D6 00`), `KEY\0` (`CB C5 D9 00`), `DATA`
  (`C4 C1 D4 C1`), `DOWN` (`C4 CF D7 CE`) tags.
- The high bit of each tag byte is set; mask with `0x7F` to read the ASCII tag.

The app's host OTA check (see `OtaUpdateActivity`):

- File must be at least 128 bytes.
- Bytes 112–127 must match a 16-byte value read from the device via code 147.
- The whole-file MD5 is computed and sent to the device.

The official image contains a 128-byte high-entropy blob in the trailer
(around offset `0x5A400`), referenced by the `DATA` block. It is consistent
with a signature or an encrypted section. **The app does not verify a
cryptographic signature**; the bootloader may. Treat modified images as unsafe
until the bootloader is understood.

### 14.3 OTA wire protocol

Observed in `s1/b.java`, `s1/c.java`, `s1/u.java`:

- OTA service `0000ff12-...`; notify `ff14`, write `ff15`.
- Control packets start with `0x91`; data packets with `0x20`; block packets
  with `0xA0`.
- The start command includes a subtype, block size, and the first 4 bytes of
  the image MD5.
- The device replies with `startAddress`, `blockSize`, `packetSize`,
  `allowedUpdate`, TWS flags, etc.
- `0x80` handshakes may be rejected over a normal HID handle; OTA over the
  vendor GATT service is a separate path.

Do **not** attempt a firmware write until you have:

1. A full backup of the current configuration.
2. A verified recovery path.
3. Confirmed the bootloader's verification behavior.
4. Accepted the brick/warranty risk.

---

## 15. Go implementation notes (`golinker`)

Recommended package split:

```
golinker/
  keylinker/       public device API and types
  protocol/        frames, encryption, checksum, key tables
  transport/       BLE abstraction + implementation
```

Keep app concerns (per-game profiles, persistence, UI) in the consuming app
(`openkeylinker/internal/...`), not here.

Suggested types:

```go
type DeviceInfo struct {
    VID, PID string
    Version  string
    Model    int
    Sensor   bool
    New2Ver  int
}

type KeyCode uint8

type ButtonMapping struct {
    ButtonOne, ButtonTwo KeyCode
    X, Y                 int
    // flags, timing, macro, ...
}

type MacroStep struct {
    Wait, Duration int
    X, Y           int
    // flags
}

type SensorFrame struct {
    Accel [3]int16
    Gyro  [3]int16
}
```

Suggested interfaces:

```go
type Transport interface {
    Write(ctx context.Context, frame []byte) error
    Notifications() <-chan []byte
    Close() error
}

type Device interface {
    Info(ctx context.Context) (DeviceInfo, error)
    ReadCode(ctx context.Context, code int) ([]byte, error)
    WriteCode(ctx context.Context, code int, data []byte) error
    StartSensor(ctx context.Context) (<-chan SensorFrame, error)
    Close() error
}
```

Implementation rules:

- Validate checksum and lengths before parsing.
- Keep a `seq -> request` map with timeouts.
- Serialize writes; the device is not a high-throughput pipe.
- Do not send unknown host-config codes blindly; read first, change one field,
  write back, and verify.
- Back off and re-handshake after disconnects.
- Keep protocol tables in `protocol/`, not in the UI.
- Add golden-frame tests from the existing JS codec and hardware captures.
- Version persisted profiles separately from protocol structs.

---

## 16. Probing recipes

### 16.1 Web Bluetooth (fastest)

Use the existing `keylinker-protocol` library:

```js
const ble = new KeyLinkerBLE({ namePrefix: 'G6' });
await ble.connect();
ble.on('frame', f => console.log(f.opcodeHex, f.payload));
await ble.send(0x16, [0x03, 0xdf, 0xa9, 0x01]); // handshake
await ble.send(0x91, []);                        // read device info
```

Serve over `http://localhost` (Web Bluetooth requires a secure context).

### 16.2 Windows WinRT / C#

- `BluetoothLEDevice.FromBluetoothAddressAsync` + `GetGattServicesAsync`.
- Subscribe to the notify characteristic.
- Send encrypted frames with `WriteValueAsync`.
- Use `BluetoothCacheMode.Uncached` and retry when another app owns the GATT.

### 16.3 HID (Switch mode)

- `HidSharp` or WebHID with VID `0x057E`, PID `0x2009`.
- Read report `0x30`; parse accel/gyro at 13–24.
- Keep Steam running with a gyro-using Desktop Layout if you need the IMU
  enabled; the controller otherwise sends `0x3F` (no IMU).

### 16.4 Capture and diff

To map unknown host fields (lights, motors, macros):

1. Read and save the current configuration.
2. Change exactly one field in the official app.
3. Capture the encrypted BLE writes/notifications.
4. Decrypt with the JS codec and diff the bytes.
5. Write the candidate frame back and observe the device.
6. Document the field and add a regression test.

---

## 17. Known unknowns / TODO

- Exact code ID → field mapping for host settings (rockers, triggers, motors,
  turbo, lighting, EQ, NFC, other).
- Lighting payload layout and effect flags (`data4`, `data5`).
- Motor payload layout and the meaning of `LQ`/`RQ`/`offtime`.
- The full layout of code 147 and the firmware hash record.
- The event format of `0x1F` button/axis reports.
- Host macro block encoding (`0x27` blocks) and the exact step grid.
- Bootloader signature/verification of the `.fot` trailer blob.
- Profile slots (`c0(1..8)`) and per-profile differences.
- 2.4G vs Bluetooth differences beyond the BLE channel being unavailable.
- Whether the vendor BLE channel can be kept alive in Xbox mode for anything
  beyond configuration/button reports (raw IMU was not observed).

---

## 18. Reference map

| File / class | Contents |
|---|---|
| `util/e.java` | frame builders, encryption `h()`/`g()`, tables |
| `util/d.java` | byte/bit/hex helpers |
| `util/c.java` | key/button code table |
| `util/b.java` | GATT, write queue, service discovery |
| `util/b1.java` | profile/config logic, command calls, response dispatch |
| `util/f.java` | cloud/config serialization (macros, locations, ...) |
| `HostUpCloudBean` | host settings model (motors, lights, macros) |
| `HostMenuBean` | capability bits and menu data |
| `OtaUpdateActivity` | OTA API check, MD5, base-hash check |
| `s1/b.java`, `s1/c.java`, `s1/u.java` | OTA transport and packet builder |
| `w1/l.java` | on-device macro editor |
| `l2/n.java` | button mapping + mapping macro editor |
| `../keylinker-protocol/lib/keylinker.js` | verified JS codec |
| `../keylinker-protocol/PROTOCOL.md` | original Spanish notes |
| `../firmware/Fw-1006-2013-0105.fot` | official G6 V2 image used for OTA analysis |

---

## 19. Safety checklist

- Backup configuration before writing.
- Change one field at a time.
- Never flash an image you did not obtain from the vendor unless you accept the
  brick risk.
- Do not leave motors at maximum for long periods.
- Do not send large unknown frames; a malformed `len` can reset the session.
- Keep the vendor app/phone disconnected while probing; only one GATT client
  should own the device.
