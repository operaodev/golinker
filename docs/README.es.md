# GoLinker

[English](../README.md) | [Español](README.es.md) | [Русский](README.ru.md) | [日本語](README.ja.md) | [中文](README.zh.md) | [Português](README.pt.md)

GoLinker es una biblioteca Go que implementa el protocolo de configuración de mandos **KeyLinker**, utilizado por muchos gamepads Bluetooth. La aplicación posee el descubrimiento, emparejamiento, conexiones BLE/HID y las notificaciones; GoLinker construye y analiza los frames del protocolo, serializa las peticiones y mantiene una vista en caché de cada configuración leída del mando.

Ver [PROTOCOL.md](../PROTOCOL.md) para la referencia completa del protocolo.

## Cómo funciona el protocolo KeyLinker

Los mandos compatibles exponen un servicio GATT de configuración:

| Rol | UUID |
| --- | --- |
| Servicio principal | `d7f010e0-660d-46e9-96c3-19c4148bdab5` |
| Característica de escritura | `d7f010e1-660d-46e9-96c3-19c4148bdab5` |
| Característica de notificación | `d7f010e2-660d-46e9-96c3-19c4148bdab5` |
| Servicio alternativo | `00010203-0405-0607-0809-0a0b0c0d1912` |

Un frame en texto plano es:

```text
[opcode] [len] [seq] [rand] [payload...] [checksum]
```

- `len` es el largo total del frame (`payload + 5`).
- `seq` correlaciona cada respuesta con su petición.
- El checksum es una suma de tabla plegada; los frames se ofuscan con una transformación XOR reversible antes de escribirlos en la característica.
- Algunas operaciones usan **frames empaquetados** donde los bits altos de `len` llevan una etiqueta y los bits altos de `seq` llevan una etiqueta de chunk.
- Las respuestas normalmente llegan por la característica de notificación envueltas en el opcode `0x19` y repiten el `seq` de la petición.

El flujo de sesión es: conectar y suscribirse a notificaciones, handshake `0x16 [03 DF A9 01]`, leer información del dispositivo `0x91` y capacidades `0xB0 [00 01]`, luego leer/escribir registros de configuración. Los registros más grandes que el límite de paquete se leen/escriben por chunks (`0xB6`, `0xB7`, `0xB0` types 3/4/5, `0xB5`, escrituras `0x34`-`0x37`).

GoLinker implementa esta capa:

- `Transport` es la única frontera de conexión.
- `Open` verifica compatibilidad desde `ServiceUUIDs`, hace el handshake y carga `DeviceInfo`, `Capabilities` y todas las cachés de las features.
- Un único worker serializa los comandos, mientras un read loop despacha las respuestas por secuencia/opcode.
- Todos los métodos `Read*` devuelven una copia de la caché cargada por `Open`.
- Los métodos `Write*` validan contra el layout cacheado del firmware, preservan bytes crudos/flags no decodificados, envían los frames del protocolo y actualizan la caché solo tras el ack del mando.
- Los métodos `Reset*` escriben la configuración por defecto/identidad documentada para esa feature.

## Inicio rápido

Implementá `Transport` sobre el mando ya conectado:

```go
type Transport interface {
    Write(ctx context.Context, frame []byte) error
    Notifications() <-chan []byte
    // ServiceUUIDs returns the GATT service UUIDs advertised by the controller.
    ServiceUUIDs() []string
}
```

`Notifications` debe entregar los bytes cifrados de la notificación sin cambios; la aplicación mantiene viva la suscripción y reenvía cada notificación.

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

`Open` devuelve error si el mando no anuncia un servicio compatible, si falla el handshake o si falla alguna lectura inicial. `WithTimeout` cambia el timeout por petición (5 segundos por defecto). `Close` detiene el worker y el read loop y cancela cualquier consulta de firmware en segundo plano; nunca cierra el transporte de la aplicación.

Los helpers de compatibilidad pueden usarse antes de conectar:

```go
golinker.IsCompatibleService(uuid) // case-insensitive check of one UUID
golinker.IsCompatible(serviceUUIDs) // true if any advertised UUID matches
```

## Identidad e información de firmware

```go
info, err := dev.ReadInfo(ctx)
// info.VID, info.PID, info.Version, info.Model, info.Sensor, info.RawHex...

caps, err := dev.ReadCapabilities(ctx)
// caps.MotorCount, caps.Motors, caps.LightZones, caps.Lights,
// caps.MacroSlots, caps.Macros, caps.Turbo, caps.ChangeKey,
// caps.TriggerLeft/Right, caps.RockerLeft/Right, caps.Sensor...
```

`ReadInfo` lee `0x91` (VID/PID/versión de firmware/modelo/flags de sensor); `ReadCapabilities` lee el bloque de capacidades de 11 bytes desde `0xB0 [00 01]`. Las cachés de features usan estos valores para detectar motores, zonas de luz y slots de macros.

### Consulta de versión de firmware

`Open` inicia la consulta HTTP de metadatos de firmware en una goroutine en segundo plano, así que abrir el dispositivo no espera la red. La consulta compara la versión del mando leída en `ReadInfo` con la release publicada:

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

`ReadFirmware(ctx)` espera la finalización si se llama antes y devuelve una copia de `FirmwareStatus` (`Current *DeviceInfo`, `LatestVersion`, `Updated`, `Release *FirmwareRelease`). Un error de red/HTTP se devuelve aquí, no desde `Open`. No se implementa flasheo OTA.

## Uso de las features

### Remapeo de botones (`Change Key`)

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

- `ButtonMapping.Entries` está ordenado según el layout físico del mando; `Input` es el botón físico y `Output` el botón emitido.
- Botones con nombre: `ButtonA/B/X/Y`, `ButtonUp/Down/Left/Right`, `ButtonL1/L2/L3`, `ButtonR1/R2/R3`, `ButtonPlus/Minus`. Los códigos desconocidos del firmware se preservan como `Key0xNN`.
- Formato wire `0xB6`/`0x36`: la escritura es una tabla delta en orden físico (`0` significa mantener el botón físico) dividida en chunks de 15 bytes. `Reset` escribe deltas identidad.

### Joysticks y triggers

Ambos usan el `AnalogCurve` compartido (`[x1, y1, x2, y2]` en una grilla `0..255`; la respuesta va de `(0,0)` por ambos puntos hasta `(255,255)`):

```go
var curve golinker.AnalogCurve = golinker.AnalogCurveQuick
// Presets: AnalogCurveDefault, Quick, Slow, Smooth, Fine
// Custom values are any valid ordered curve:
curve = golinker.AnalogCurve{40, 20, 200, 230}
if !curve.Valid() { /* x1 > x2, y1 > y2, or jump at rest */ }
```

`Center` y `Range` son bytes crudos del firmware (`0..255`), no porcentajes. Los valores por defecto que usan los resets son `2` y `2`.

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
- `Exchange` intercambia lados izquierdo/derecho en el firmware (`bit 2` de ambos bytes de flags). Los joysticks también guardan `ReverseX`/`ReverseY` en los bits 0/1.
- `ResetJoysticks`/`ResetTriggers` ponen ambos lados en center `2`, range `2`, `AnalogCurveDefault` y limpian los flags de reverse/exchange.

### Iluminación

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

- La longitud de `LightingZones.Entries` debe coincidir con la cantidad de zonas detectadas desde `Capabilities` (`LightZones`); escribir otra cantidad falla.
- Formato wire `0xB7`/`0x37`: 6 bytes por zona (`R,G,B, byte bajo de velocidad, bits altos de velocidad + bit de breathing, brillo`), chunks de 15 bytes.
- No hay `ResetLightingZones`; leé, editá y volvé a escribir las zonas.

### Vibración y apagado por inactividad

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

- `Vibration.Motors` tiene un `Motor{Percent}` por motor detectado desde `Capabilities` (`MotorCount`/`Motors`).
- `Percent` está normalizado `0..1` y se limita al escribir; el byte wire es `round(percent * 255)`. Presets: `VibrationWeak (0.25)`, `Medium (0.5)`, `Strong (0.75)`, `Maximum (1.0)`, `Default (0.5)`.
- Bytes de shutdown 5..8 de `0xB3`: `ShutdownInfinite` escribe `FF FF FF FF`; si no, `ShutdownAfter` se codifica en unidades de 5 ms en un campo little-endian de 32 bits.
- Escribir la configuración de motores guarda intensidades; **no** hace vibrar el mando. La activación host (rumble XInput/HID) es responsabilidad de la aplicación.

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

- Los botones soportados y el subconjunto auto-capable se leen de `0xB0 [chunk, 04]` y se validan contra el orden del mapeo.
- `TurboSpeed` es `1..30`; los valores fuera de rango se saturan a min/max. `TurboMapping` usa el registro de 14 bytes `0xB4` y la escritura `0x34`; se preservan bytes no decodificados/global keys.
- Modos: `TurboModeOff`, `TurboModeManual`, `TurboModeAuto`.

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

Reglas de macros:

- Botones aceptados: `A/B/X/Y`, D-pad, `L1/L2/L3`, `R1/R2/R3`, `Plus/Minus`.
- Las diagonales del D-pad son combinaciones de una vertical (`Up`/`Down`) y una horizontal (`Left`/`Right`) en el mismo paso; máximo una vertical + una horizontal por paso (sin duplicados del mismo eje ni 3 direcciones).
- `StickDirection`: `StickNeutral`, `StickUp`, `StickUpRight`, `StickRight`, `StickDownRight`, `StickDown`, `StickDownLeft`, `StickLeft`, `StickUpLeft`; una dirección por stick por paso.
- `Duration` y `Pause` distinto de cero deben ser `>= 20ms` y múltiplos de `5ms`; `Pause == 0` se codifica como `20ms`. El máximo es `65535 * 5ms`.
- Los pasos vacíos (sin botones y sticks neutrales) se descartan antes de encodear. Después de filtrar debe quedar ≥1 paso activo y como máximo 8 pasos activos (16 filas wire; cada paso emite fila de presión + fila de liberación).
- `Loop=true` requiere `Repeat > 0`, múltiplo de `5ms`, máximo `4095 * 5ms` (`20.475s`); `Loop=false` requiere `Repeat == 0`.
- El layout de macros se lee de `0xB0 [chunk, 05]` (RLE); la cantidad de slots viene de `Capabilities`. Las escrituras usan `0x35` con el slot como length tag y el chunk como sequence tag, chunks de 15 bytes con pausas de 150ms. `ResetMacros` configura los primeros cuatro slots A/B/X/Y para emitir su botón (100ms de presión, 20ms de pausa) y limpia los slots extra.
- En el firmware G6V2 probado, un macro con loop necesita al menos dos pasos activos para repetir al dispararse con un solo toque.

### Diagnóstico

`RawRequest(ctx, opcode, payload)` envía una petición simple y devuelve el payload crudo de respuesta sin interpretarlo; usalo solo para diagnóstico u opcodes experimentales.

## Notas y limitaciones

- Las features varían por mando; usá siempre `Capabilities` y las listas de entradas de cada feature en vez de asumir cantidades.
- Las curvas en el mando son dos puntos de control; la interpolación del firmware entre puntos no la calcula esta biblioteca.
- La lectura de giroscopio/IMU, la calibración host y el procesamiento de ejes (deadzone/curvas/smoothing) pertenecen a la aplicación; aquí solo se implementa el protocolo de configuración.
- El mapeo persistente de sensibilidad/radio del giroscopio y las actualizaciones OTA de firmware no están implementados.
- Los flags y bytes desconocidos de los registros se preservan al escribir; los valores inválidos devuelven error antes de enviar cualquier frame.
