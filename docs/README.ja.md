# GoLinker

[English](../README.md) | [Español](README.es.md) | [Русский](README.ru.md) | [日本語](README.ja.md) | [中文](README.zh.md) | [Português](README.pt.md)

GoLinker は、多くの Bluetooth ゲームパッドで使われている **KeyLinker** コントローラー設定プロトコルを実装した Go ライブラリです。デバイスの検出、ペアリング、BLE/HID 接続、通知の管理はアプリケーションが行います。GoLinker はプロトコルフレームの生成・解析、リクエストの直列化、コントローラーから読み取った各設定のキャッシュを担当します。

プロトコルの詳細は [PROTOCOL.md](../PROTOCOL.md) を参照してください。

## KeyLinker プロトコルの仕組み

対応コントローラーは設定用の GATT サービスを公開します。

| 役割 | UUID |
| --- | --- |
| プライマリサービス | `d7f010e0-660d-46e9-96c3-19c4148bdab5` |
| 書き込み特性 | `d7f010e1-660d-46e9-96c3-19c4148bdab5` |
| 通知特性 | `d7f010e2-660d-46e9-96c3-19c4148bdab5` |
| 代替サービス | `00010203-0405-0607-0809-0a0b0c0d1912` |

平文フレームは次の形式です。

```text
[opcode] [len] [seq] [rand] [payload...] [checksum]
```

- `len` はフレーム全体の長さ（`payload + 5`）です。
- `seq` は応答をリクエストと対応付けます。
- チェックサムは折り返しテーブル方式で、フレームは特性へ書き込む前に可逆的な XOR で難読化されます。
- 一部の操作は **パック済みフレーム** を使い、`len` の上位ビットにタグ、`seq` の上位ビットにチャンクタグを格納します。
- 応答は通常、通知特性に opcode `0x19` で包まれ、リクエストの `seq` を返します。

セッションフローは、接続して通知を購読し、ハンドシェイク `0x16 [03 DF A9 01]`、デバイス情報 `0x91`、機能情報 `0xB0 [00 01]` を読み取り、その後で設定レコードを読み書きします。パケット上限を超えるレコードはチャンク単位で読み書きされます（`0xB6`、`0xB7`、`0xB0` kind 3/4/5、`0xB5`、書き込み `0x34`〜`0x37`）。

GoLinker はこのレイヤーを実装します。

- `Transport` が唯一の接続境界です。
- `Open` は `ServiceUUIDs` から互換性を検証し、ハンドシェイクを実行して `DeviceInfo`、`Capabilities`、全機能のキャッシュを読み込みます。
- 単一の worker がコマンドを直列化し、read loop がシーケンス/opcode で応答を振り分けます。
- すべての `Read*` メソッドは `Open` で読み込んだキャッシュのコピーを返します。
- `Write*` メソッドはキャッシュされたファームウェアのレイアウトで検証し、未デコードのバイト/フラグを保持したままプロトコルフレームを送信し、コントローラーの ack 後にだけキャッシュを更新します。
- `Reset*` メソッドはその機能の文書化されたデフォルト/初期状態を書き込みます。

## クイックスタート

接続済みのコントローラー上に `Transport` を実装します。

```go
type Transport interface {
    Write(ctx context.Context, frame []byte) error
    Notifications() <-chan []byte
    // ServiceUUIDs returns the GATT service UUIDs advertised by the controller.
    ServiceUUIDs() []string
}
```

`Notifications` は暗号化された通知バイトをそのまま返す必要があります。アプリケーションが購読を維持し、すべての通知を転送します。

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

`Open` は互換サービスが広告されていない場合、ハンドシェイクが失敗した場合、または初期設定の読み取りが失敗した場合にエラーを返します。`WithTimeout` は 1 リクエストのタイムアウトを変更します（既定 5 秒）。`Close` は worker/read loop を停止し、バックグラウンドのファームウェア問い合わせをキャンセルしますが、アプリケーションの transport は閉じません。

接続前に互換性ヘルパーを使えます。

```go
golinker.IsCompatibleService(uuid) // case-insensitive check of one UUID
golinker.IsCompatible(serviceUUIDs) // true if any advertised UUID matches
```

## 識別情報とファームウェア情報

```go
info, err := dev.ReadInfo(ctx)
// info.VID, info.PID, info.Version, info.Model, info.Sensor, info.RawHex...

caps, err := dev.ReadCapabilities(ctx)
// caps.MotorCount, caps.Motors, caps.LightZones, caps.Lights,
// caps.MacroSlots, caps.Macros, caps.Turbo, caps.ChangeKey,
// caps.TriggerLeft/Right, caps.RockerLeft/Right, caps.Sensor...
```

`ReadInfo` は `0x91`（VID/PID/ファームウェアバージョン/モデル/センサーフラグ）を読みます。`ReadCapabilities` は `0xB0 [00 01]` から 11 バイトの機能ブロックを読みます。各機能キャッシュはこれらの値を使ってモーター、ライトゾーン、マクロスロット数を検出します。

### ファームウェアバージョン取得

`Open` はファームウェアメタデータの HTTP 取得をバックグラウンドの goroutine で開始するため、デバイスを開く処理はネットワークを待ちません。取得処理は `ReadInfo` のバージョンと公開リリースを比較します。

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

`ReadFirmware(ctx)` は早く呼ばれた場合は完了を待ち、`FirmwareStatus` のコピー（`Current *DeviceInfo`、`LatestVersion`、`Updated`、`Release *FirmwareRelease`）を返します。ネットワーク/HTTP エラーは `Open` ではなくここで返されます。OTA 書き込みは実装されていません。

## 機能の使い方

### ボタンリマップ（`Change Key`）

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

- `ButtonMapping.Entries` はコントローラーの物理キーレイアウト順です。`Input` は物理ボタン、`Output` は出力ボタンです。
- 名前付きボタン: `ButtonA/B/X/Y`、`ButtonUp/Down/Left/Right`、`ButtonL1/L2/L3`、`ButtonR1/R2/R3`、`ButtonPlus/Minus`。未知のファームウェアキーコードは `Key0xNN` として保持されます。
- ワイヤ形式 `0xB6`/`0x36`: 書き込みは物理順の差分テーブル（`0` は物理ボタンのまま）で、15 バイトごとのチャンクに分かれます。`Reset` は差分 0 の初期テーブルを書きます。

### ジョイスティックとトリガー

どちらも共通の `AnalogCurve`（`0..255` グリッドの `[x1, y1, x2, y2]`。応答は `(0,0)` から 2 点を通り `(255,255)` へ）を使います。

```go
var curve golinker.AnalogCurve = golinker.AnalogCurveQuick
// Presets: AnalogCurveDefault, Quick, Slow, Smooth, Fine
// Custom values are any valid ordered curve:
curve = golinker.AnalogCurve{40, 20, 200, 230}
if !curve.Valid() { /* x1 > x2, y1 > y2, or jump at rest */ }
```

`Center` と `Range` はファームウェアの生バイト値（`0..255`）で、パーセントではありません。リセットの既定値は `2` と `2` です。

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

- `JoystickSide { Center, Range, Curve, ReverseX, ReverseY }`、`Joysticks { Left, Right, Exchange }`（`0xB1`/`0x31`）。
- `TriggerSide { Center, Range, Curve }`、`Triggers { Left, Right, Exchange }`（`0xB2`/`0x32`）。
- `Exchange` は左右をファームウェア上で交換します（両側フラグバイトの bit 2）。ジョイスティックは `ReverseX`/`ReverseY` を bit 0/1 に保持します。
- `ResetJoysticks`/`ResetTriggers` は両側を center `2`、range `2`、`AnalogCurveDefault` にし、reverse/exchange フラグを解除します。

### ライティング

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

- `LightingZones.Entries` の長さは `Capabilities` の `LightZones` と一致している必要があります（異なる数は書き込みエラー）。
- ワイヤ形式 `0xB7`/`0x37`: 1 ゾーン 6 バイト（`R,G,B, 速度下位バイト, 速度上位ビット + breathing ビット, 明るさ`）、15 バイトチャンク。
- `ResetLightingZones` はありません。ゾーンを読んで編集し書き戻します。

### 振動と無操作シャットダウン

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

- `Vibration.Motors` は `Capabilities`（`MotorCount`/`Motors`）で検出したモーターごとの `Motor{Percent}` を持ちます。
- `Percent` は `0..1` に正規化され、書き込み時にクランプされます。ワイヤバイトは `round(percent * 255)`。プリセット: `VibrationWeak (0.25)`、`Medium (0.5)`、`Strong (0.75)`、`Maximum (1.0)`、`Default (0.5)`。
- `0xB3` のバイト 5..8 がシャットダウン: `ShutdownInfinite` は `FF FF FF FF`、それ以外は `ShutdownAfter` を 5ms 単位の 32bit little-endian で格納します。
- モーター設定の書き込みは強度設定を保存するだけで、**振動は開始しません**。ホストからのアクティベーション（XInput/HID rumble）はアプリケーションの役割です。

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

- 対応ボタンと auto 対応サブセットは `0xB0 [chunk, 04]` から読み取り、マッピング順で検証します。
- `TurboSpeed` は `1..30` で、範囲外は min/max にクランプされます。`TurboMapping` は 14 バイトの `0xB4` レコードと `0x34` 書き込みを使用し、未デコードバイト/global keys を保持します。
- モード: `TurboModeOff`、`TurboModeManual`、`TurboModeAuto`。

### マクロ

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

マクロのルール:

- 許可ボタン: `A/B/X/Y`、D-pad、`L1/L2/L3`、`R1/R2/R3`、`Plus/Minus`。
- D-pad の斜めは同じステップ内の縦 1 つ（`Up`/`Down`）と横 1 つ（`Left`/`Right`）の組み合わせです。1 ステップにつき縦 1 + 横 1 まで（同軸重複や 3 方向は不可）。
- `StickDirection`: `StickNeutral`、`StickUp`、`StickUpRight`、`StickRight`、`StickDownRight`、`StickDown`、`StickDownLeft`、`StickLeft`、`StickUpLeft`。各ステップでスティックごとに 1 方向。
- `Duration` と非ゼロの `Pause` は `20ms` 以上かつ `5ms` の倍数です。`Pause == 0` は `20ms` としてエンコードされます。最大は `65535 * 5ms`。
- 空のステップ（ボタンなし・スティック中立）はエンコード前に破棄されます。フィルタ後、有効なステップが 1 以上、最大 8 アクティブステップ（16 のワイヤ行。各ステップは押下行 + 解放行を出力）。
- `Loop=true` は `Repeat > 0`、`5ms` の倍数、最大 `4095 * 5ms`（`20.475s`）。`Loop=false` は `Repeat == 0` が必要です。
- マクロレイアウトは `0xB0 [chunk, 05]`（RLE）から読み、スロット数は `Capabilities` から取得します。書き込みは `0x35`、slot を length tag、chunk を sequence tag とし、15 バイトチャンクと 150ms の待機を使います。`ResetMacros` は最初の 4 スロット A/B/X/Y をそれぞれのボタンを出力するよう設定し（100ms 押下、20ms ポーズ）、追加スロットは空にします。
- 検証した G6V2 ファームウェアでは、ループマクロは 1 回の押下で繰り返すために最低 2 つのアクティブステップが必要です。

### 診断

`RawRequest(ctx, opcode, payload)` は単純なリクエストを送り、解釈せずにレスポンスの生 payload を返します。診断や実験的な opcode にのみ使用してください。

## 注意と制限

- 機能はコントローラーごとに異なります。数を仮定せず、常に `Capabilities` と各機能のエントリ一覧を使用してください。
- コントローラー上のカーブは 2 つの制御点です。点間の補間はこのライブラリでは計算しません。
- ジャイロ/IMU の読み取り、ホスト側のキャリブレーション、軸処理（deadzone/カーブ/smoothing）はアプリケーションの責務です。ここでは設定プロトコルのみを実装します。
- ジャイロの感度/半径の永続マッピングとファームウェアの OTA 更新は未実装です。
- 書き込み時は未デコードのフラグやバイトを保持し、無効な値はフレーム送出前にエラーを返します。
