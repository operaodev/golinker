# GoLinker

[English](../README.md) | [Español](README.es.md) | [Русский](README.ru.md) | [日本語](README.ja.md) | [中文](README.zh.md) | [Português](README.pt.md)

GoLinker é uma biblioteca Go que implementa o protocolo de configuração de controles **KeyLinker**, usado por muitos gamepads Bluetooth. A aplicação é responsável pela descoberta, pareamento, conexões BLE/HID e notificações; o GoLinker monta e analisa os frames do protocolo, serializa requisições e mantém um cache de cada configuração lida do controle.

Veja [PROTOCOL.md](../PROTOCOL.md) para a referência completa do protocolo.

## Como funciona o protocolo KeyLinker

Controles compatíveis expõem um serviço GATT de configuração:

| Papel | UUID |
| --- | --- |
| Serviço principal | `d7f010e0-660d-46e9-96c3-19c4148bdab5` |
| Característica de escrita | `d7f010e1-660d-46e9-96c3-19c4148bdab5` |
| Característica de notificação | `d7f010e2-660d-46e9-96c3-19c4148bdab5` |
| Serviço alternativo | `00010203-0405-0607-0809-0a0b0c0d1912` |

Um frame em texto claro é:

```text
[opcode] [len] [seq] [rand] [payload...] [checksum]
```

- `len` é o tamanho total do frame (`payload + 5`).
- `seq` correlaciona cada resposta com sua requisição.
- O checksum é uma soma de tabela dobrada; os frames são ofuscados com um XOR reversível antes de serem escritos na característica.
- Algumas operações usam **frames empacotados**, nos quais os bits altos de `len` carregam uma tag e os bits altos de `seq` carregam a tag do chunk.
- As respostas normalmente chegam pela característica de notificação encapsuladas no opcode `0x19` e ecoam o `seq` da requisição.

O fluxo da sessão é: conectar e assinar notificações, handshake `0x16 [03 DF A9 01]`, ler informações do dispositivo `0x91` e capacidades `0xB0 [00 01]`, depois ler/escrever registros de configuração. Registros maiores que o limite do pacote são lidos/escritos em chunks (`0xB6`, `0xB7`, `0xB0` kinds 3/4/5, `0xB5`, escritas `0x34`-`0x37`).

O GoLinker implementa essa camada:

- `Transport` é a única fronteira de conexão.
- `Open` verifica compatibilidade por `ServiceUUIDs`, realiza o handshake e carrega `DeviceInfo`, `Capabilities` e todos os caches de recursos.
- Um único worker serializa comandos, enquanto uma read loop distribui respostas por sequência/opcode.
- Todos os métodos `Read*` retornam uma cópia do cache carregado pelo `Open`.
- Os métodos `Write*` validam contra o layout em cache do firmware, preservam bytes crus/flags não decodificados, enviam os frames do protocolo e só atualizam o cache após o ack do controle.
- Os métodos `Reset*` gravam a configuração padrão/identidade documentada para aquele recurso.

## Início rápido

Implemente `Transport` sobre o controle já conectado:

```go
type Transport interface {
    Write(ctx context.Context, frame []byte) error
    Notifications() <-chan []byte
    // ServiceUUIDs returns the GATT service UUIDs advertised by the controller.
    ServiceUUIDs() []string
}
```

`Notifications` deve entregar os bytes criptografados da notificação sem alterações; a aplicação mantém a assinatura ativa e encaminha cada notificação.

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

`Open` retorna erro se o controle não anunciar um serviço compatível, se o handshake falhar ou se alguma leitura inicial falhar. `WithTimeout` altera o timeout por requisição (5 segundos por padrão). `Close` para o worker/read loop e cancela qualquer busca de firmware em segundo plano; nunca fecha o transporte da aplicação.

Os helpers de compatibilidade podem ser usados antes de conectar:

```go
golinker.IsCompatibleService(uuid) // verificação sem diferenciar maiúsculas/minúsculas
golinker.IsCompatible(serviceUUIDs) // true se algum UUID anunciado corresponder
```

## Identidade e informações de firmware

```go
info, err := dev.ReadInfo(ctx)
// info.VID, info.PID, info.Version, info.Model, info.Sensor, info.RawHex...

caps, err := dev.ReadCapabilities(ctx)
// caps.MotorCount, caps.Motors, caps.LightZones, caps.Lights,
// caps.MacroSlots, caps.Macros, caps.Turbo, caps.ChangeKey,
// caps.TriggerLeft/Right, caps.RockerLeft/Right, caps.Sensor...
```

`ReadInfo` lê `0x91` (VID/PID/versão do firmware/modelo/flags de sensor); `ReadCapabilities` lê o bloco de capacidades de 11 bytes de `0xB0 [00 01]`. Os caches dos recursos usam esses valores para detectar motores, zonas de luz e slots de macro.

### Consulta de versão do firmware

`Open` inicia a consulta HTTP dos metadados de firmware em uma goroutine em segundo plano, então abrir o dispositivo não espera pela rede. A consulta compara a versão lida em `ReadInfo` com a versão publicada:

```go
dev.FirmwareDone() // fecha quando a consulta HTTP termina

select {
case <-dev.FirmwareDone():
    status, err := dev.ReadFirmware(ctx)
    if err != nil {
        // mostrar erro da consulta
    } else {
        // UI: status.Current, status.LatestVersion, status.Updated, status.Release
    }
default:
    // UI: "verificando firmware..."
}
```

`ReadFirmware(ctx)` espera a conclusão se chamado antes e retorna uma cópia de `FirmwareStatus` (`Current *DeviceInfo`, `LatestVersion`, `Updated`, `Release *FirmwareRelease`). Erros de rede/HTTP são retornados aqui, não pelo `Open`. Gravação OTA não está implementada.

## Uso dos recursos

### Remapeamento de botões (`Change Key`)

```go
mapping, err := dev.ReadButtonMapping(ctx)
for i := range mapping.Entries {
    if mapping.Entries[i].Input == golinker.ButtonA {
        mapping.Entries[i].Output = golinker.ButtonB
    }
}
// ou: mapping, err = mapping.WithOutput(golinker.ButtonA, golinker.ButtonB)
err = dev.WriteButtonMapping(ctx, mapping)

err = dev.ResetButtonMapping(ctx) // mapeamento identidade: cada botão para si mesmo
```

- `ButtonMapping.Entries` está ordenado pelo layout físico do controle; `Input` é o botão físico e `Output` é o botão emitido.
- Botões nomeados: `ButtonA/B/X/Y`, `ButtonUp/Down/Left/Right`, `ButtonL1/L2/L3`, `ButtonR1/R2/R3`, `ButtonPlus/Minus`. Códigos desconhecidos do firmware são preservados como `Key0xNN`.
- Formato wire `0xB6`/`0x36`: a escrita é uma tabela delta na ordem física (`0` mantém o botão físico) dividida em chunks de 15 bytes. `Reset` grava deltas identidade.

### Joysticks e gatilhos

Ambos usam o `AnalogCurve` compartilhado (`[x1, y1, x2, y2]` em uma grade `0..255`; a resposta vai de `(0,0)` pelos dois pontos até `(255,255)`):

```go
var curve golinker.AnalogCurve = golinker.AnalogCurveQuick
// Presets: AnalogCurveDefault, Quick, Slow, Smooth, Fine
// Valores customizados: qualquer curva ordenada válida:
curve = golinker.AnalogCurve{40, 20, 200, 230}
if !curve.Valid() { /* x1 > x2, y1 > y2 ou salto em repouso */ }
```

`Center` e `Range` são bytes crus do firmware (`0..255`), não porcentagens. Os padrões usados pelos resets são `2` e `2`.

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
- `Exchange` troca os lados esquerdo/direito no firmware (`bit 2` dos dois bytes de flags). Os joysticks também guardam `ReverseX`/`ReverseY` nos bits 0/1.
- `ResetJoysticks`/`ResetTriggers` definem ambos os lados com center `2`, range `2`, `AnalogCurveDefault` e limpam as flags reverse/exchange.

### Iluminação

```go
zones, err := dev.ReadLightingZones(ctx)
// zones.Entries tem uma entrada Lighting por zona informada pelo firmware
l := &zones.Entries[0]
l.Color = golinker.RGB{R: 255, G: 0, B: 0}
l.Brightness = 200
l.Breathing = true
l.Speed = 512 // 0..2047 (campo wire de 11 bits)
err = dev.WriteLightingZones(ctx, zones)
```

- O tamanho de `LightingZones.Entries` deve coincidir com o número de zonas detectadas em `Capabilities` (`LightZones`); escrever outra quantidade falha.
- Formato wire `0xB7`/`0x37`: 6 bytes por zona (`R,G,B, byte baixo da velocidade, bits altos da velocidade + bit de breathing, brilho`), chunks de 15 bytes.
- Não existe `ResetLightingZones`; leia, edite e escreva as zonas de volta.

### Vibração e desligamento por inatividade

```go
v, err := dev.ReadVibration(ctx)
for i := range v.Motors {
    v.Motors[i].Percent = golinker.VibrationStrong // 0.75
}
v.ShutdownAfter = 2 * time.Minute
v.ShutdownInfinite = false
err = dev.WriteVibration(ctx, v)

err = dev.ResetVibration(ctx) // todos os motores detectados para 0.5, preserva o shutdown
```

- `Vibration.Motors` tem um `Motor{Percent}` por motor detectado em `Capabilities` (`MotorCount`/`Motors`).
- `Percent` é normalizado `0..1` e limitado na escrita; o byte wire é `round(percent * 255)`. Presets: `VibrationWeak (0.25)`, `Medium (0.5)`, `Strong (0.75)`, `Maximum (1.0)`, `Default (0.5)`.
- Bytes de shutdown 5..8 de `0xB3`: `ShutdownInfinite` grava `FF FF FF FF`; caso contrário, `ShutdownAfter` é codificado em unidades de 5 ms em um campo little-endian de 32 bits.
- Escrever a configuração dos motores guarda as intensidades; **não** faz o controle vibrar. A ativação no host (rumble XInput/HID) é responsabilidade da aplicação.

### Turbo

```go
turbo, err := dev.ReadTurboMapping(ctx)
// turbo.Entries lista os botões informados por 0xB0 kind 4, ex.: A,B,X,Y,L1,R1,L2,R2
for i := range turbo.Entries {
    if turbo.Entries[i].Button == golinker.ButtonA {
        turbo.Entries[i].Mode = golinker.TurboModeManual // off, manual, auto
    }
}
turbo.Speed = golinker.TurboSpeedQuick // 1..30; presets Slow=10, Medium=20, Quick=30
err = dev.WriteTurboMapping(ctx, turbo)
err = dev.ResetTurboMapping(ctx) // todos os modos off; speed e bytes não decodificados preservados
```

- Os botões suportados e o subconjunto auto-capable são lidos de `0xB0 [chunk, 04]` e validados contra a ordem do mapeamento.
- `TurboSpeed` é `1..30`; valores fora do intervalo são ajustados para min/max. `TurboMapping` usa o registro de 14 bytes `0xB4` e a escrita `0x34`; bytes não decodificados/global keys são preservados.
- Modos: `TurboModeOff`, `TurboModeManual`, `TurboModeAuto`.

### Macros

```go
macros, err := dev.ReadMacros(ctx)
// macros.Entries: slots 0..3 correspondem aos botões A, B, X, Y.
// Slots extras do firmware aparecem com Button vazio.

m := golinker.Macro{
    Loop:   true,
    Repeat: 500 * time.Millisecond, // intervalo do loop; 0/desativado quando Loop=false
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

Regras de macros:

- Botões aceitos: `A/B/X/Y`, D-pad, `L1/L2/L3`, `R1/R2/R3`, `Plus/Minus`.
- Diagonais do D-pad são combinações de uma direção vertical (`Up`/`Down`) e uma horizontal (`Left`/`Right`) no mesmo passo; no máximo uma vertical + uma horizontal por passo (sem duplicatas no mesmo eixo nem três direções).
- `StickDirection`: `StickNeutral`, `StickUp`, `StickUpRight`, `StickRight`, `StickDownRight`, `StickDown`, `StickDownLeft`, `StickLeft`, `StickUpLeft`; uma direção por stick por passo.
- `Duration` e `Pause` diferente de zero devem ser `>= 20ms` e múltiplos de `5ms`; `Pause == 0` é codificado como `20ms`. O máximo é `65535 * 5ms`.
- Passos vazios (sem botões e com sticks neutros) são descartados antes de codificar. Após o filtro deve haver ≥1 passo ativo e no máximo 8 passos ativos (16 linhas wire; cada passo gera linha de pressão + linha de liberação).
- `Loop=true` exige `Repeat > 0`, múltiplo de `5ms`, máximo `4095 * 5ms` (`20.475s`); `Loop=false` exige `Repeat == 0`.
- O layout de macro é lido de `0xB0 [chunk, 05]` (RLE); a quantidade de slots vem de `Capabilities`. As escritas usam `0x35` com o slot como length tag e o chunk como sequence tag, chunks de 15 bytes com pausas de 150ms. `ResetMacros` configura os quatro primeiros slots A/B/X/Y para emitir o botão correspondente (100ms de pressão, 20ms de pausa) e limpa os slots extras.
- No firmware G6V2 testado, um macro em loop precisa de pelo menos dois passos ativos para repetir ao ser acionado com um único toque.

### Diagnóstico

`RawRequest(ctx, opcode, payload)` envia uma requisição simples e retorna o payload cru da resposta sem interpretá-lo; use apenas para diagnóstico ou opcodes experimentais.

## Notas e limitações

- Os recursos variam por controle; use sempre `Capabilities` e as listas de entradas de cada recurso em vez de assumir quantidades.
- As curvas no controle são dois pontos de controle; a interpolação do firmware entre os pontos não é calculada por esta biblioteca.
- Leitura de giroscópio/IMU, calibração no host e processamento de eixos (deadzone/curvas/smoothing) pertencem à aplicação; aqui é implementado apenas o protocolo de configuração.
- O mapeamento persistente de sensibilidade/raio do giroscópio e atualizações OTA de firmware não estão implementados.
- Flags e bytes desconhecidos dos registros são preservados na escrita; valores inválidos retornam erro antes de qualquer frame ser enviado.
