# GoLinker

[English](../README.md) | [Español](README.es.md) | [Русский](README.ru.md) | [日本語](README.ja.md) | [中文](README.zh.md) | [Português](README.pt.md)

GoLinker 是一个 Go 库，实现许多蓝牙手柄使用的 **KeyLinker** 手柄配置协议。设备发现、配对、BLE/HID 连接和通知由应用程序负责；GoLinker 负责构建和解析协议帧、串行化请求，并缓存从手柄读取的每项配置。

完整协议参考见 [PROTOCOL.md](../PROTOCOL.md)。

## KeyLinker 协议工作原理

兼容手柄提供配置 GATT 服务：

| 角色 | UUID |
| --- | --- |
| 主服务 | `d7f010e0-660d-46e9-96c3-19c4148bdab5` |
| 写特征 | `d7f010e1-660d-46e9-96c3-19c4148bdab5` |
| 通知特征 | `d7f010e2-660d-46e9-96c3-19c4148bdab5` |
| 备用服务 | `00010203-0405-0607-0809-0a0b0c0d1912` |

明文帧格式：

```text
[opcode] [len] [seq] [rand] [payload...] [checksum]
```

- `len` 为帧总长度（`payload + 5`）。
- `seq` 用于将响应与请求关联。
- 校验和为折叠表校验；帧在写入特征前会用可逆 XOR 变换进行混淆。
- 部分操作使用**打包帧**：`len` 高位携带标签，`seq` 高位携带分块标签。
- 响应通常以 opcode `0x19` 包装通过通知特征返回，并回显请求的 `seq`。

会话流程：连接并订阅通知，握手 `0x16 [03 DF A9 01]`，读取设备信息 `0x91` 和功能块 `0xB0 [00 01]`，然后读写配置记录。超过包大小限制的记录按分块读写（`0xB6`、`0xB7`、`0xB0` kind 3/4/5、`0xB5`，写入 `0x34`-`0x37`）。

GoLinker 实现该层：

- `Transport` 是唯一连接边界。
- `Open` 根据 `ServiceUUIDs` 检查兼容性，执行握手，并加载 `DeviceInfo`、`Capabilities` 及所有功能缓存。
- 单个 worker 串行化命令，读循环按序列号/opcode 分发响应。
- 所有 `Read*` 方法返回 `Open` 加载的缓存副本。
- `Write*` 方法按缓存的固件布局校验，保留未解码字节/标志位，发送协议帧，仅在控制器确认后更新缓存。
- `Reset*` 方法写入该功能文档中定义的默认/初始配置。

## 快速开始

在已连接的控制器上实现 `Transport`：

```go
type Transport interface {
    Write(ctx context.Context, frame []byte) error
    Notifications() <-chan []byte
    // ServiceUUIDs returns the GATT service UUIDs advertised by the controller.
    ServiceUUIDs() []string
}
```

`Notifications` 必须原样返回加密的通知字节；应用程序负责维持订阅并转发每条通知。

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

若控制器未广播兼容服务、握手失败或初始配置读取失败，`Open` 返回错误。`WithTimeout` 修改单次请求超时（默认 5 秒）。`Close` 停止 worker/读循环并取消后台固件查询，绝不会关闭应用程序的 transport。

连接前可使用兼容性辅助函数：

```go
golinker.IsCompatibleService(uuid) // case-insensitive check of one UUID
golinker.IsCompatible(serviceUUIDs) // true if any advertised UUID matches
```

## 设备信息与固件信息

```go
info, err := dev.ReadInfo(ctx)
// info.VID, info.PID, info.Version, info.Model, info.Sensor, info.RawHex...

caps, err := dev.ReadCapabilities(ctx)
// caps.MotorCount, caps.Motors, caps.LightZones, caps.Lights,
// caps.MacroSlots, caps.Macros, caps.Turbo, caps.ChangeKey,
// caps.TriggerLeft/Right, caps.RockerLeft/Right, caps.Sensor...
```

`ReadInfo` 读取 `0x91`（VID/PID/固件版本/型号/传感器标志）；`ReadCapabilities` 读取来自 `0xB0 [00 01]` 的 11 字节功能块。各功能缓存使用这些值检测马达、灯光区域和宏槽位数量。

### 固件版本查询

`Open` 在后台 goroutine 中发起固件元数据 HTTP 查询，因此打开设备不会等待网络。查询将 `ReadInfo` 中的控制器版本与公开版本比较：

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

`ReadFirmware(ctx)` 若提前调用会等待完成，并返回 `FirmwareStatus` 副本（`Current *DeviceInfo`、`LatestVersion`、`Updated`、`Release *FirmwareRelease`）。网络/HTTP 错误由这里返回，而不是 `Open`。未实现 OTA 刷写。

## 功能用法

### 按键重映射（`Change Key`）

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

- `ButtonMapping.Entries` 按控制器物理按键布局排序；`Input` 是物理按键，`Output` 是输出按键。
- 命名按键：`ButtonA/B/X/Y`、`ButtonUp/Down/Left/Right`、`ButtonL1/L2/L3`、`ButtonR1/R2/R3`、`ButtonPlus/Minus`。未知固件键码保留为 `Key0xNN`。
- 线格式 `0xB6`/`0x36`：写入为按物理顺序排列的差异表（`0` 表示保持物理按键），按 15 字节分块。`Reset` 写入恒等差异表。

### 摇杆与扳机

两者共用 `AnalogCurve`（`0..255` 网格中的 `[x1, y1, x2, y2]`；响应从 `(0,0)` 经过两个点到 `(255,255)`）：

```go
var curve golinker.AnalogCurve = golinker.AnalogCurveQuick
// Presets: AnalogCurveDefault, Quick, Slow, Smooth, Fine
// Custom values are any valid ordered curve:
curve = golinker.AnalogCurve{40, 20, 200, 230}
if !curve.Valid() { /* x1 > x2, y1 > y2, or jump at rest */ }
```

`Center` 和 `Range` 是固件原始字节（`0..255`），不是百分比。重置默认值为 `2` 和 `2`。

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

- `JoystickSide { Center, Range, Curve, ReverseX, ReverseY }`；`Joysticks { Left, Right, Exchange }`（`0xB1`/`0x31`）。
- `TriggerSide { Center, Range, Curve }`；`Triggers { Left, Right, Exchange }`（`0xB2`/`0x32`）。
- `Exchange` 在固件中交换左右侧（两侧标志字节的 bit 2）。摇杆还将 `ReverseX`/`ReverseY` 存放在 bit 0/1。
- `ResetJoysticks`/`ResetTriggers` 将两侧设为 center `2`、range `2`、`AnalogCurveDefault`，并清除 reverse/exchange 标志。

### 灯光

```go
zones, err := dev.ReadLightingZones(ctx)
// zones.Entries has one Lightning entry per firmware-reported zone
l := &zones.Entries[0]
l.Color = golinker.RGB{R: 255, G: 0, B: 0}
l.Brightness = 200
l.Breathing = true
l.Speed = 512 // 0..2047 (11-bit wire field)
err = dev.WriteLightingZones(ctx, zones)
```

- `LightingZones.Entries` 数量必须与 `Capabilities`（`LightZones`）检测到的灯光区域数一致；写入不同数量会失败。
- 线格式 `0xB7`/`0x37`：每区域 6 字节（`R,G,B, 速度低字节, 速度高位 + breathing 位, 亮度`），15 字节分块。
- 没有 `ResetLightingZones`；读取、修改后写回区域。

### 振动与无操作关机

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

- `Vibration.Motors` 包含根据 `Capabilities`（`MotorCount`/`Motors`）检测到的每个马达的 `Motor{Percent}`。
- `Percent` 归一化为 `0..1`，写入时钳制；线字节为 `round(percent * 255)`。预设：`VibrationWeak (0.25)`、`Medium (0.5)`、`Strong (0.75)`、`Maximum (1.0)`、`Default (0.5)`。
- `0xB3` 字节 5..8 为关机设置：`ShutdownInfinite` 写入 `FF FF FF FF`；否则 `ShutdownAfter` 以 5ms 为单位写入 32 位小端字段。
- 写入马达配置只保存强度设置，**不会**让手柄振动。主机激活（XInput/HID rumble）由应用程序负责。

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

- 支持的按键和 auto 支持子集从 `0xB0 [chunk, 04]` 读取，并按映射顺序校验。
- `TurboSpeed` 范围 `1..30`，超范围值会钳制到 min/max。`TurboMapping` 使用 14 字节 `0xB4` 记录和 `0x34` 写入；保留未解码字节/global keys。
- 模式：`TurboModeOff`、`TurboModeManual`、`TurboModeAuto`。

### 宏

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

宏规则：

- 允许按键：`A/B/X/Y`、D-pad、`L1/L2/L3`、`R1/R2/R3`、`Plus/Minus`。
- D-pad 斜向为同一步中一个垂直方向（`Up`/`Down`）加一个水平方向（`Left`/`Right`）；每步最多一个垂直 + 一个水平（不可同轴重复或三个方向）。
- `StickDirection`：`StickNeutral`、`StickUp`、`StickUpRight`、`StickRight`、`StickDownRight`、`StickDown`、`StickDownLeft`、`StickLeft`、`StickUpLeft`；每步每个摇杆只能一个方向。
- `Duration` 和非零 `Pause` 必须 `>= 20ms` 且为 `5ms` 的倍数；`Pause == 0` 编码为 `20ms`。最大 `65535 * 5ms`。
- 编码前会丢弃没有按键且摇杆归中的空步骤。过滤后必须至少 1 个有效步骤，最多 8 个有效步骤（16 条线行；每步产生按下行 + 释放行）。
- `Loop=true` 需要 `Repeat > 0`、`5ms` 的倍数，最大 `4095 * 5ms`（`20.475s`）；`Loop=false` 需要 `Repeat == 0`。
- 宏布局从 `0xB0 [chunk, 05]`（RLE）读取；槽位数量来自 `Capabilities`。写入使用 `0x35`，slot 作为 length tag、chunk 作为 sequence tag，15 字节分块并间隔 150ms。`ResetMacros` 将前四个 A/B/X/Y 槽设为输出对应按键（100ms 按下、20ms 暂停），额外槽位清空。
- 在测试过的 G6V2 固件上，循环宏至少需要两个有效步骤，单次按下才会重复。

### 诊断

`RawRequest(ctx, opcode, payload)` 发送简单请求并原样返回响应 payload，不做解释；仅用于诊断或实验性 opcode。

## 注意事项与限制

- 功能因控制器而异；请始终使用 `Capabilities` 和各功能条目列表，不要假设数量。
- 设备上的曲线为两个控制点；库不计算固件在两点之间的插值。
- 陀螺仪/IMU 读取、主机端校准和轴处理（deadzone/曲线/平滑）属于应用程序；此处只实现配置协议。
- 未实现陀螺仪灵敏度/半径的持久映射和固件 OTA 更新。
- 写入时保留未解码的标志位和字节；无效值会在发送帧前返回错误。
