# GoLinker

[English](../README.md) | [Español](README.es.md) | [Русский](README.ru.md) | [日本語](README.ja.md) | [中文](README.zh.md) | [Português](README.pt.md)

GoLinker — библиотека на Go, реализующая протокол настройки геймпадов **KeyLinker**, используемый во многих Bluetooth-контроллерах. Приложение отвечает за обнаружение, сопряжение, BLE/HID-подключения и уведомления; GoLinker формирует и разбирает кадры протокола, сериализует запросы и хранит кэшированное представление каждой конфигурации, прочитанной из контроллера.

Полное описание протокола: [PROTOCOL.md](../PROTOCOL.md).

## Как работает протокол KeyLinker

Совместимые контроллеры предоставляют GATT-сервис конфигурации:

| Роль | UUID |
| --- | --- |
| Основной сервис | `d7f010e0-660d-46e9-96c3-19c4148bdab5` |
| Характеристика записи | `d7f010e1-660d-46e9-96c3-19c4148bdab5` |
| Характеристика уведомлений | `d7f010e2-660d-46e9-96c3-19c4148bdab5` |
| Альтернативный сервис | `00010203-0405-0607-0809-0a0b0c0d1912` |

Кадр в открытом виде:

```text
[opcode] [len] [seq] [rand] [payload...] [checksum]
```

- `len` — полная длина кадра (`payload + 5`).
- `seq` связывает ответ с запросом.
- Контрольная сумма вычисляется по таблице; перед записью в характеристику кадры обфусцируются обратимым XOR.
- Некоторые операции используют **упакованные кадры**, где старшие биты `len` несут тег, а старшие биты `seq` — тег чанка.
- Ответы обычно приходят через характеристику уведомлений в обёртке opcode `0x19` и повторяют `seq` запроса.

Последовательность сессии: подключение и подписка на уведомления, handshake `0x16 [03 DF A9 01]`, чтение информации об устройстве `0x91` и возможностей `0xB0 [00 01]`, затем чтение/запись конфигурационных записей. Записи больше лимита пакета читаются/пишутся чанками (`0xB6`, `0xB7`, `0xB0` виды 3/4/5, `0xB5`, записи `0x34`-`0x37`).

GoLinker реализует этот слой:

- `Transport` — единственная граница подключения.
- `Open` проверяет совместимость по `ServiceUUIDs`, выполняет handshake и загружает `DeviceInfo`, `Capabilities` и кэши всех возможностей.
- Один worker сериализует команды, а read loop распределяет ответы по sequence/opcode.
- Все методы `Read*` возвращают копию кэша, загруженного в `Open`.
- Методы `Write*` валидируют данные по кэшированному layout прошивки, сохраняют не декодированные байты/флаги, отправляют кадры протокола и обновляют кэш только после подтверждения контроллера.
- Методы `Reset*` записывают документированную конфигурацию по умолчанию/идентичности для данной возможности.

## Быстрый старт

Реализуйте `Transport` поверх уже подключённого контроллера:

```go
type Transport interface {
    Write(ctx context.Context, frame []byte) error
    Notifications() <-chan []byte
    // ServiceUUIDs returns the GATT service UUIDs advertised by the controller.
    ServiceUUIDs() []string
}
```

`Notifications` должен возвращать зашифрованные байты уведомления без изменений; приложение поддерживает подписку и пересылает каждое уведомление.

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

`Open` возвращает ошибку, если контроллер не анонсирует совместимый сервис, если не удался handshake или начальное чтение конфигурации. `WithTimeout` задаёт таймаут одного запроса (по умолчанию 5 секунд). `Close` останавливает worker и read loop и отменяет фоновый запрос версии прошивки; транспорт приложения никогда не закрывается.

Проверка совместимости до подключения:

```go
golinker.IsCompatibleService(uuid) // case-insensitive check of one UUID
golinker.IsCompatible(serviceUUIDs) // true if any advertised UUID matches
```

## Идентификация и информация о прошивке

```go
info, err := dev.ReadInfo(ctx)
// info.VID, info.PID, info.Version, info.Model, info.Sensor, info.RawHex...

caps, err := dev.ReadCapabilities(ctx)
// caps.MotorCount, caps.Motors, caps.LightZones, caps.Lights,
// caps.MacroSlots, caps.Macros, caps.Turbo, caps.ChangeKey,
// caps.TriggerLeft/Right, caps.RockerLeft/Right, caps.Sensor...
```

`ReadInfo` читает `0x91` (VID/PID/версия прошивки/модель/флаги сенсора); `ReadCapabilities` читает 11-байтовый блок возможностей из `0xB0 [00 01]`. Кэши возможностей используют эти значения для определения моторов, зон подсветки и слотов макросов.

### Запрос версии прошивки

`Open` запускает HTTP-запрос метаданных прошивки в фоновой горутине, поэтому открытие устройства не ждёт сеть. Запрос сравнивает версию контроллера из `ReadInfo` с опубликованным релизом:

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

`ReadFirmware(ctx)` ждёт завершения, если вызван раньше, и возвращает копию `FirmwareStatus` (`Current *DeviceInfo`, `LatestVersion`, `Updated`, `Release *FirmwareRelease`). Ошибка сети/HTTP возвращается здесь, а не из `Open`. OTA-прошивка не реализована.

## Использование возможностей

### Переназначение кнопок (`Change Key`)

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

- `ButtonMapping.Entries` упорядочены по физическому layout контроллера; `Input` — физическая кнопка, `Output` — выдаваемая кнопка.
- Именованные кнопки: `ButtonA/B/X/Y`, `ButtonUp/Down/Left/Right`, `ButtonL1/L2/L3`, `ButtonR1/R2/R3`, `ButtonPlus/Minus`. Неизвестные коды прошивки сохраняются как `Key0xNN`.
- Wire-формат `0xB6`/`0x36`: запись — таблица дельт в физическом порядке (`0` значит оставить физическую кнопку), разбитая на чанки по 15 байт. `Reset` записывает идентичные дельты.

### Джойстики и триггеры

Оба используют общий `AnalogCurve` (`[x1, y1, x2, y2]` в сетке `0..255`; отклик идёт от `(0,0)` через обе точки до `(255,255)`):

```go
var curve golinker.AnalogCurve = golinker.AnalogCurveQuick
// Presets: AnalogCurveDefault, Quick, Slow, Smooth, Fine
// Custom values are any valid ordered curve:
curve = golinker.AnalogCurve{40, 20, 200, 230}
if !curve.Valid() { /* x1 > x2, y1 > y2, or jump at rest */ }
```

`Center` и `Range` — сырые байты прошивки (`0..255`), не проценты. Значения по умолчанию для reset — `2` и `2`.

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
- `Exchange` меняет левую/правую стороны в прошивке (`bit 2` обоих байтов флагов). Джойстики также хранят `ReverseX`/`ReverseY` в битах 0/1.
- `ResetJoysticks`/`ResetTriggers` устанавливают обе стороны: center `2`, range `2`, `AnalogCurveDefault`, и сбрасывают флаги reverse/exchange.

### Подсветка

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

- Длина `LightingZones.Entries` должна совпадать с количеством зон из `Capabilities` (`LightZones`); запись другого количества завершится ошибкой.
- Wire-формат `0xB7`/`0x37`: 6 байт на зону (`R,G,B, младший байт скорости, старшие биты скорости + бит breathing, яркость`), чанки по 15 байт.
- `ResetLightingZones` нет; прочитайте, измените и запишите зоны обратно.

### Вибрация и отключение при бездействии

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

- `Vibration.Motors` содержит один `Motor{Percent}` на каждый мотор, определённый из `Capabilities` (`MotorCount`/`Motors`).
- `Percent` нормализован `0..1` и ограничивается при записи; байт wire: `round(percent * 255)`. Пресеты: `VibrationWeak (0.25)`, `Medium (0.5)`, `Strong (0.75)`, `Maximum (1.0)`, `Default (0.5)`.
- Байты shutdown 5..8 из `0xB3`: `ShutdownInfinite` пишет `FF FF FF FF`; иначе `ShutdownAfter` кодируется в единицах 5 мс в 32-битном little-endian поле.
- Запись конфигурации моторов сохраняет настройки интенсивности; она **не** запускает вибрацию. Активация на хосте (XInput/HID rumble) — задача приложения.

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

- Поддерживаемые кнопки и auto-capable подмножество читаются из `0xB0 [chunk, 04]` и проверяются по порядку маппинга.
- `TurboSpeed` — `1..30`; значения вне диапазона ограничиваются min/max. `TurboMapping` использует 14-байтовую запись `0xB4` и запись `0x34`; не декодированные байты/global keys сохраняются.
- Режимы: `TurboModeOff`, `TurboModeManual`, `TurboModeAuto`.

### Макросы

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

Правила макросов:

- Допустимые кнопки: `A/B/X/Y`, D-pad, `L1/L2/L3`, `R1/R2/R3`, `Plus/Minus`.
- Диагонали D-pad — комбинация одной вертикальной (`Up`/`Down`) и одной горизонтальной (`Left`/`Right`) в одном шаге; максимум одна вертикальная + одна горизонтальная на шаг (без дублей по оси и без трёх направлений).
- `StickDirection`: `StickNeutral`, `StickUp`, `StickUpRight`, `StickRight`, `StickDownRight`, `StickDown`, `StickDownLeft`, `StickLeft`, `StickUpLeft`; одно направление на стик за шаг.
- `Duration` и ненулевой `Pause` должны быть `>= 20ms` и кратны `5ms`; `Pause == 0` кодируется как `20ms`. Максимум `65535 * 5ms`.
- Пустые шаги (без кнопок и с нейтральными стиками) отбрасываются до кодирования. После фильтрации должно остаться ≥1 активный шаг и не более 8 активных шагов (16 строк wire; каждый шаг даёт строку нажатия + строку отпускания).
- `Loop=true` требует `Repeat > 0`, кратного `5ms`, максимум `4095 * 5ms` (`20.475s`); `Loop=false` требует `Repeat == 0`.
- Layout макроса читается из `0xB0 [chunk, 05]` (RLE); число слотов берётся из `Capabilities`. Записи идут через `0x35`, слот — length tag, чанк — sequence tag, чанки по 15 байт с паузами 150ms. `ResetMacros` настраивает первые четыре слота A/B/X/Y на выдачу соответствующей кнопки (100ms нажатие, 20ms пауза) и очищает дополнительные слоты.
- На протестированной прошивке G6V2 макрос с loop требует минимум двух активных шагов, чтобы повторяться при одиночном нажатии.

### Диагностика

`RawRequest(ctx, opcode, payload)` отправляет простой запрос и возвращает сырой payload ответа без интерпретации; используйте только для диагностики или экспериментальных opcode.

## Примечания и ограничения

- Возможности зависят от контроллера; всегда используйте `Capabilities` и списки записей конкретной возможности, а не предполагайте количества.
- Кривые на устройстве — две контрольные точки; интерполяцию между ними библиотека не вычисляет.
- Чтение гироскопа/IMU, калибровка на хосте и обработка осей (deadzone/кривые/smoothing) относятся к приложению; здесь реализован только протокол конфигурации.
- Постоянное сопоставление чувствительности/радиуса гироскопа и OTA-обновления прошивки не реализованы.
- Неизвестные флаги и байты записей сохраняются при записи; недопустимые значения возвращают ошибку до отправки кадра.
