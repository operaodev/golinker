package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/operaodev/golinker"
	"github.com/operaodev/golinker/internal/hidpro"
	"github.com/operaodev/golinker/internal/xinput"
)

type hidActivator struct{ dev *hidpro.Device }

func (h hidActivator) Rumble(ctx context.Context, left, right float64, duration time.Duration) error {
	return h.dev.Rumble(left, right, duration)
}

type xinputActivator struct{ dev *xinput.Device }

func (x xinputActivator) Rumble(ctx context.Context, left, right float64, duration time.Duration) error {
	return x.dev.Rumble(left, right, duration)
}

type hidState struct {
	time    time.Time
	id      byte
	buttons []string
	sticks  [4]int16
	accel   [3]int16
	gyro    [3]int16
}

func main() {
	address := flag.String("address", "", "BLE MAC of the KeyLinker/APP identity")
	scan := flag.Bool("scan", false, "scan BLE devices and exit")
	scanFor := flag.Duration("scan-time", 8*time.Second, "BLE scan duration")
	tests := flag.String("tests", "info,sensor,motors,lights,macros", "comma-separated tests")
	yes := flag.Bool("yes", false, "allow configuration writes")
	hidVID := flag.String("hid-vid", "057e", "Pro Controller HID vendor id")
	hidPID := flag.String("hid-pid", "2009", "Pro Controller HID product id")
	noHID := flag.Bool("no-hid", false, "do not open the HID gamepad collection")
	noXInput := flag.Bool("no-xinput", false, "do not use a visible XInput input service")
	macroSlot := flag.Int("macro-slot", 0, "macro slot 0..7 (M1..M6,ML,MR)")
	macroLayout := flag.String("macro-layout", "auto", "macro key-column order, or auto to read it from the controller")
	macroSeconds := flag.Int("macro-seconds", 10, "seconds to wait for the macro trigger")
	buttonSeconds := flag.Int("button-seconds", 20, "seconds to capture physical HID buttons")
	sensorSeconds := flag.Int("sensor-seconds", 4, "stationary sensor capture duration")
	debug := flag.Bool("debug", false, "print encrypted protocol frames")
	flag.Parse()

	ctx := context.Background()
	if *scan {
		if err := scanBLE(ctx, *scanFor); err != nil {
			fatal(err)
		}
		return
	}
	if *address == "" {
		fatal(fmt.Errorf("-address is required (or use -scan)"))
	}
	if strings.Contains(strings.ToLower(*tests), "persist") {
		runAnalogPersistence(ctx, *address, *yes, *debug)
		return
	}

	var (
		port *bleTransport
		err  error
	)
	for attempt := 1; attempt <= 5; attempt++ {
		port, err = openBLE(ctx, *address)
		if err == nil {
			break
		}
		fmt.Fprintf(os.Stderr, "BLE intento %d/5: %v\n", attempt, err)
		time.Sleep(800 * time.Millisecond)
	}
	if err != nil {
		fatal(err)
	}
	defer port.Close()
	var opts []golinker.Option
	if *debug {
		opts = append(opts, golinker.WithDebug(func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "[proto] "+format+"\n", args...)
		}))
	}

	var hid *hidpro.Device
	if !*noHID {
		vid, _ := strconv.ParseUint(*hidVID, 16, 16)
		pid, _ := strconv.ParseUint(*hidPID, 16, 16)
		hid, err = hidpro.Open(uint16(vid), uint16(pid))
		if err != nil {
			fmt.Fprintf(os.Stderr, "HID no disponible: %v\n", err)
		} else {
			defer hid.Close()
			fmt.Printf("HID: %04x:%04x input=%d output=%d\n", hid.VendorID, hid.ProductID, hid.InputLen, hid.OutputLen)
			if err := hid.EnableIMUAndRumble(); err != nil {
				fmt.Fprintf(os.Stderr, "HID init: %v\n", err)
			} else {
				fmt.Println("HID init/IMU/rumble enviado")
			}
			opts = append(opts, golinker.WithActivator(hidActivator{dev: hid}))
		}
	}

	var xpad *xinput.Device
	if !*noXInput {
		xpad, err = xinput.Open()
		if err != nil {
			if strings.Contains(strings.ToLower(*tests), "services") {
				fmt.Fprintln(os.Stderr, "input service xinput: not present")
			}
		} else {
			fmt.Printf("input service xinput: controller #%d\n", xpad.Index)
			opts = append(opts, golinker.WithActivator(xinputActivator{dev: xpad}))
		}
	}

	dev, err := golinker.Open(ctx, port, opts...)
	if err != nil {
		fatal(err)
	}
	defer dev.Close()

	info, err := dev.Info(ctx)
	if err != nil {
		fatal(fmt.Errorf("device info: %w", err))
	}
	caps, err := dev.Capabilities(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "capabilities: %v\n", err)
	}
	fmt.Printf("Mando: VID=%s PID=%s fw=%s modelo=%d sensor=%v\n", info.VID, info.PID, info.Version, info.Model, info.Sensor)
	if caps != nil {
		fmt.Printf("Capacidades: motores=%d luces=%d macros=%d sensor=%v\n", caps.MotorCount, caps.LightZones, caps.MacroSlots, caps.Sensor)
	}

	wanted := strings.Split(strings.ToLower(*tests), ",")
	has := func(name string) bool {
		for _, v := range wanted {
			v = strings.TrimSpace(v)
			if v == "all" || v == name {
				return true
			}
		}
		return false
	}

	if has("services") {
		runServiceTest(hid, xpad, info, caps)
	}
	if has("analog") {
		runAnalogSettingsTest(ctx, dev, *yes)
	}
	if has("mappings") {
		runMappingsTest(ctx, dev, *yes)
	}
	if has("turbo") {
		runTurboTest(ctx, dev, *yes)
	}
	if has("other") {
		runOtherTest(ctx, dev, *yes)
	}
	if has("sensorcal") {
		if err := dev.EnterSensorCalibration(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "[sensorcal]", err)
		} else {
			fmt.Println("[sensorcal] modo de calibración del sensor solicitado")
		}
	}
	if has("buttons") {
		runButtonTest(hid, time.Duration(*buttonSeconds)*time.Second)
	}
	if has("sensor") {
		runSensorTest(ctx, dev, hid, time.Duration(*sensorSeconds)*time.Second)
	}
	var restoreLights func()
	if has("lights") {
		restoreLights = runLightTest(ctx, dev, caps, *yes)
	}
	if has("lights4") {
		runFourZoneProbe(ctx, dev, *yes)
	}
	if has("lightfx") {
		runLightFXTest(ctx, dev, *yes)
	}
	if has("lightmax") {
		runLightSpeedTest(ctx, dev, *yes, 2047, "máxima")
	}
	if has("lightmin") {
		runLightSpeedTest(ctx, dev, *yes, 0, "mínima")
	}
	if has("lightmid") {
		runLightSpeedTest(ctx, dev, *yes, 128, "media")
	}
	if has("motors") {
		runMotorTest(ctx, dev, caps, *yes, dev.HasRumble())
	}
	if restoreLights != nil {
		restoreLights()
	}
	if has("macros") {
		runMacroTest(ctx, dev, hid, caps, *macroSlot, *macroLayout, *yes, time.Duration(*macroSeconds)*time.Second)
	}
}

func runServiceTest(hid *hidpro.Device, xpad *xinput.Device, info *golinker.DeviceInfo, caps *golinker.Capabilities) {
	fmt.Println("\n[servicios]")
	fmt.Println("  config.gatt: KeyLinker d7f010e0")
	if info != nil {
		fmt.Printf("  device.info: VID=%s PID=%s fw=%s sensor=%v\n", info.VID, info.PID, info.Version, info.Sensor)
	}
	if caps != nil {
		fmt.Printf("  feature.block: sensor=%v motors=%d lights=%d macros=%d\n", caps.Sensor, caps.MotorCount, caps.LightZones, caps.MacroSlots)
	}
	reports := map[byte]bool{}
	if hid != nil {
		deadline := time.After(1500 * time.Millisecond)
		for {
			select {
			case <-deadline:
				goto hidDone
			case r, ok := <-hid.Reports():
				if !ok {
					goto hidDone
				}
				if len(r.Data) > 0 {
					reports[r.Data[0]] = true
				}
			}
		}
	hidDone:
		var ids []string
		for id := range reports {
			ids = append(ids, fmt.Sprintf("0x%02x", id))
		}
		sort.Strings(ids)
		fmt.Printf("  input.hid: %04x:%04x in=%d out=%d reports=%s\n", hid.VendorID, hid.ProductID, hid.InputLen, hid.OutputLen, strings.Join(ids, ","))
		if reports[0x30] {
			fmt.Println("  imu.source: HID report 0x30")
		} else if reports[0x3f] {
			fmt.Println("  imu.source: none (HID report 0x3F has no IMU)")
		} else {
			fmt.Println("  imu.source: unknown (no report observed)")
		}
	} else {
		fmt.Println("  input.hid: not opened")
	}
	if xpad != nil {
		fmt.Printf("  input.xinput: controller #%d\n", xpad.Index)
		if st, err := xpad.State(); err == nil {
			fmt.Printf("  xinput.state: LX=%.2f LY=%.2f RX=%.2f RY=%.2f LT=%.2f RT=%.2f\n",
				st.LeftX, st.LeftY, st.RightX, st.RightY, st.LeftTrigger, st.RightTrigger)
		}
		fmt.Println("  analog.triggers: available through XInput")
	} else {
		fmt.Println("  input.xinput: not opened")
	}
}

func openTestDevice(ctx context.Context, address string, debug bool) (*golinker.Device, func(), error) {
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		port, err := openBLE(ctx, address)
		if err != nil {
			last = err
			time.Sleep(700 * time.Millisecond)
			continue
		}
		var opts []golinker.Option
		if debug {
			opts = append(opts, golinker.WithDebug(func(format string, args ...any) {
				fmt.Fprintf(os.Stderr, "[proto] "+format+"\n", args...)
			}))
		}
		dev, err := golinker.Open(ctx, port, opts...)
		if err != nil {
			_ = port.Close()
			last = err
			time.Sleep(700 * time.Millisecond)
			continue
		}
		cleanup := func() {
			_ = dev.Close()
			_ = port.Close()
		}
		return dev, cleanup, nil
	}
	return nil, nil, last
}

func describeAnalog(stick *golinker.StickSettings, trigger *golinker.TriggerSettings) {
	fmt.Printf("[analog] sticks raw=%x left={c=%d r=%d curve=%x invX=%v invY=%v} right={c=%d r=%d curve=%x invX=%v invY=%v} swap=%v\n",
		stick.Raw[:], stick.Left.Center, stick.Left.Range, stick.Left.Curve, stick.Left.InvertX, stick.Left.InvertY,
		stick.Right.Center, stick.Right.Range, stick.Right.Curve, stick.Right.InvertX, stick.Right.InvertY, stick.Swap)
	fmt.Printf("[analog] triggers raw=%x left={c=%d r=%d curve=%x} right={c=%d r=%d curve=%x} swap=%v\n",
		trigger.Raw[:], trigger.Left.Center, trigger.Left.Range, trigger.Left.Curve,
		trigger.Right.Center, trigger.Right.Range, trigger.Right.Curve, trigger.Swap)
}

func runOtherTest(ctx context.Context, dev *golinker.Device, allowWrite bool) {
	fmt.Println("\n[other]")
	m, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[other] lectura:", err)
		return
	}
	if m.ShutdownInfinite() {
		fmt.Println("[other] apagado por inactividad: infinito")
	} else {
		fmt.Printf("[other] apagado por inactividad: %s\n", m.ShutdownAfter())
	}
	if !allowWrite {
		fmt.Println("[other] solo lectura (falta -yes)")
		return
	}
	backup := m
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dev.WriteMotorConfig(rctx, backup); err != nil {
			fmt.Fprintln(os.Stderr, "[other] RESTAURAR:", err)
		}
	}()
	if m.ShutdownInfinite() {
		_ = m.SetShutdownAfter(10 * time.Minute)
	} else {
		_ = m.SetShutdownAfter(m.ShutdownAfter() + time.Minute)
	}
	if err := dev.WriteMotorConfig(ctx, m); err != nil {
		fmt.Fprintln(os.Stderr, "[other] escritura:", err)
		return
	}
	got, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[other] verificación:", err)
		return
	}
	fmt.Printf("[other] cambio temporal verificado: %s\n", got.ShutdownAfter())
}

func runTurboTest(ctx context.Context, dev *golinker.Device, allowWrite bool) {
	fmt.Println("\n[turbo]")
	t, err := dev.ReadTurboSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[turbo] lectura:", err)
		return
	}
	fmt.Printf("[turbo] speed=%d global=%02x,%02x supported=%d raw=%x\n", t.Speed, uint16(t.GlobalKeys[0]), uint16(t.GlobalKeys[1]), len(t.Supported), t.Raw[:])
	for _, k := range t.Keys {
		if k.Mode != golinker.TurboNone {
			fmt.Printf("  key=0x%02x mode=%d\n", uint16(k.Key), k.Mode)
		}
	}
	if !allowWrite {
		fmt.Println("[turbo] solo lectura (falta -yes)")
		return
	}
	if err := dev.WriteTurboSettings(ctx, *t); err != nil {
		fmt.Fprintln(os.Stderr, "[turbo] escritura:", err)
		return
	}
	back, err := dev.ReadTurboSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[turbo] verificación:", err)
		return
	}
	fmt.Printf("[turbo] no-op write conservado: %v\n", bytes.Equal(t.Raw[:], back.Raw[:]))
}

func runMappingsTest(ctx context.Context, dev *golinker.Device, allowWrite bool) {
	fmt.Println("\n[mappings] Change Key")
	m, err := dev.ReadButtonMappings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[mappings] lectura:", err)
		return
	}
	fmt.Printf("[mappings] %d entradas\n", len(m.Pairs))
	for i, p := range m.Pairs {
		fmt.Printf("  %2d: 0x%02x -> 0x%02x\n", i+1, uint16(p.Input), uint16(p.Output))
	}
	if !allowWrite {
		fmt.Println("[mappings] solo lectura (falta -yes)")
		return
	}
	if err := dev.WriteButtonMappings(ctx, *m); err != nil {
		fmt.Fprintln(os.Stderr, "[mappings] escritura:", err)
		return
	}
	back, err := dev.ReadButtonMappings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[mappings] verificación:", err)
		return
	}
	same := len(back.Pairs) == len(m.Pairs)
	for i := 0; same && i < len(m.Pairs); i++ {
		same = back.Pairs[i].Output == m.Pairs[i].Output
	}
	fmt.Printf("[mappings] no-op write aceptado y conservado: %v\n", same)
}

func runAnalogSettingsTest(ctx context.Context, dev *golinker.Device, allowWrite bool) {
	fmt.Println("\n[analog] configuración persistente de sticks y gatillos")
	stick, err := dev.ReadStickSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[analog] sticks:", err)
		return
	}
	trigger, err := dev.ReadTriggerSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[analog] triggers:", err)
		return
	}
	describeAnalog(stick, trigger)
	if !allowWrite {
		fmt.Println("[analog] solo lectura (falta -yes)")
		return
	}
	// Write the same payload back and verify that it is accepted and preserved.
	if err := dev.WriteStickSettings(ctx, *stick); err != nil {
		fmt.Fprintln(os.Stderr, "[analog] escritura sticks:", err)
		return
	}
	if err := dev.WriteTriggerSettings(ctx, *trigger); err != nil {
		fmt.Fprintln(os.Stderr, "[analog] escritura triggers:", err)
		return
	}
	stickBack, err := dev.ReadStickSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[analog] verificación sticks:", err)
		return
	}
	triggerBack, err := dev.ReadTriggerSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[analog] verificación triggers:", err)
		return
	}
	fmt.Printf("[analog] no-op write aceptado: sticks=%v triggers=%v\n",
		bytes.Equal(stick.Raw[:], stickBack.Raw[:]), bytes.Equal(trigger.Raw[:], triggerBack.Raw[:]))
}

func runAnalogPersistence(ctx context.Context, address string, allowWrite, debug bool) {
	fmt.Println("[persist] verificando persistencia con desconexión/reconexión")
	dev, closeDev, err := openTestDevice(ctx, address, debug)
	if err != nil {
		fatal(err)
	}
	stick, err := dev.ReadStickSettings(ctx)
	if err != nil {
		closeDev()
		fatal(fmt.Errorf("read stick settings: %w", err))
	}
	trigger, err := dev.ReadTriggerSettings(ctx)
	if err != nil {
		closeDev()
		fatal(fmt.Errorf("read trigger settings: %w", err))
	}
	describeAnalog(stick, trigger)
	mappings, err := dev.ReadButtonMappings(ctx)
	if err != nil {
		closeDev()
		fatal(fmt.Errorf("read mappings: %w", err))
	}
	turbo, err := dev.ReadTurboSettings(ctx)
	if err != nil {
		closeDev()
		fatal(fmt.Errorf("read turbo: %w", err))
	}
	motor, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		closeDev()
		fatal(fmt.Errorf("read motor: %w", err))
	}
	fmt.Printf("[persist] mappings=%d turbo speed=%d supported=%d shutdown=%s\n",
		len(mappings.Pairs), turbo.Speed, len(turbo.Supported), motor.ShutdownAfter())
	if !allowWrite {
		closeDev()
		fmt.Println("[persist] solo lectura (falta -yes)")
		return
	}

	modifiedStick := *stick
	modifiedStick.Left.InvertX = !modifiedStick.Left.InvertX
	modifiedTrigger := *trigger
	modifiedTrigger.Swap = !modifiedTrigger.Swap
	modifiedMappings := *mappings
	modifiedMappings.Pairs = append([]golinker.ButtonMapping(nil), mappings.Pairs...)
	if len(modifiedMappings.Pairs) > 0 {
		out := golinker.KeyX
		if modifiedMappings.Pairs[0].Output == golinker.KeyX {
			out = golinker.KeyY
		}
		modifiedMappings.Pairs[0].Output = out
	}
	modifiedTurbo := *turbo
	modifiedTurbo.Speed = turbo.Speed + 1
	modifiedTurbo.Keys = append([]golinker.TurboKey(nil), turbo.Keys...)
	if len(modifiedTurbo.Keys) > 0 {
		modifiedTurbo.Keys[0].Mode = golinker.TurboManual
	}
	modifiedMotor := motor
	if motor.ShutdownInfinite() {
		_ = modifiedMotor.SetShutdownAfter(10 * time.Minute)
	} else {
		_ = modifiedMotor.SetShutdownAfter(motor.ShutdownAfter() + time.Minute)
	}
	restoreNeeded := true
	defer func() {
		if !restoreNeeded {
			return
		}
		rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		d, closeR, err := openTestDevice(rctx, address, false)
		if err != nil {
			fmt.Fprintln(os.Stderr, "[persist] RESTAURAR: no se pudo reconectar:", err)
			return
		}
		defer closeR()
		if err := d.WriteStickSettings(rctx, *stick); err != nil {
			fmt.Fprintln(os.Stderr, "[persist] RESTAURAR sticks:", err)
		}
		if err := d.WriteTriggerSettings(rctx, *trigger); err != nil {
			fmt.Fprintln(os.Stderr, "[persist] RESTAURAR triggers:", err)
		}
		if err := d.WriteButtonMappings(rctx, *mappings); err != nil {
			fmt.Fprintln(os.Stderr, "[persist] RESTAURAR mappings:", err)
		}
		if err := d.WriteTurboSettings(rctx, *turbo); err != nil {
			fmt.Fprintln(os.Stderr, "[persist] RESTAURAR turbo:", err)
		}
		if err := d.WriteMotorConfig(rctx, motor); err != nil {
			fmt.Fprintln(os.Stderr, "[persist] RESTAURAR motor:", err)
		}
		fmt.Println("[persist] restauración de emergencia enviada")
	}()

	if err := dev.WriteStickSettings(ctx, modifiedStick); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] write sticks:", err)
		closeDev()
		return
	}
	if err := dev.WriteTriggerSettings(ctx, modifiedTrigger); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] write triggers:", err)
		closeDev()
		return
	}
	if err := dev.WriteButtonMappings(ctx, modifiedMappings); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] write mappings:", err)
		closeDev()
		return
	}
	if err := dev.WriteTurboSettings(ctx, modifiedTurbo); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] write turbo:", err)
		closeDev()
		return
	}
	if err := dev.WriteMotorConfig(ctx, modifiedMotor); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] write motor:", err)
		closeDev()
		return
	}
	stickNow, err := dev.ReadStickSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] verify sticks:", err)
		closeDev()
		return
	}
	triggerNow, err := dev.ReadTriggerSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] verify triggers:", err)
		closeDev()
		return
	}
	mapNow, err := dev.ReadButtonMappings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] verify mappings:", err)
		closeDev()
		return
	}
	turboNow, err := dev.ReadTurboSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] verify turbo:", err)
		closeDev()
		return
	}
	motorNow, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] verify motor:", err)
		closeDev()
		return
	}
	fmt.Printf("[persist] tras escribir: stick invertX=%v trigger swap=%v map0=%02x turboSpeed=%d turboMode=%d shutdown=%s\n",
		stickNow.Left.InvertX, triggerNow.Swap, uint16(mapNow.Pairs[0].Output), turboNow.Speed, turboNow.Keys[0].Mode, motorNow.ShutdownAfter())
	closeDev()

	// New connection: this is the actual persistence test.
	dev2, closeDev2, err := openTestDevice(ctx, address, debug)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] reconnect:", err)
		return
	}
	stickAfter, err := dev2.ReadStickSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] read sticks after reconnect:", err)
		closeDev2()
		return
	}
	triggerAfter, err := dev2.ReadTriggerSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] read triggers after reconnect:", err)
		closeDev2()
		return
	}
	mapAfter, err := dev2.ReadButtonMappings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] read mappings after reconnect:", err)
		closeDev2()
		return
	}
	turboAfter, err := dev2.ReadTurboSettings(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] read turbo after reconnect:", err)
		closeDev2()
		return
	}
	motorAfter, err := dev2.ReadMotorConfig(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[persist] read motor after reconnect:", err)
		closeDev2()
		return
	}
	stickPersistent := stickAfter.Left.InvertX == modifiedStick.Left.InvertX &&
		bytes.Equal(stickAfter.Raw[:], modifiedStick.Encode())
	triggerPersistent := triggerAfter.Swap == modifiedTrigger.Swap &&
		bytes.Equal(triggerAfter.Raw[:], modifiedTrigger.Encode())
	mappingPersistent := len(mapAfter.Pairs) > 0 && len(modifiedMappings.Pairs) > 0 &&
		mapAfter.Pairs[0].Output == modifiedMappings.Pairs[0].Output
	turboPersistent := turboAfter.Speed == modifiedTurbo.Speed && len(turboAfter.Keys) > 0 &&
		turboAfter.Keys[0].Mode == modifiedTurbo.Keys[0].Mode
	motorPersistent := motorAfter.ShutdownAfter() == modifiedMotor.ShutdownAfter()
	fmt.Printf("[persist] reconectado: sticks=%v triggers=%v mappings=%v turbo=%v shutdown=%v\n",
		stickPersistent, triggerPersistent, mappingPersistent, turboPersistent, motorPersistent)

	if err := dev2.WriteStickSettings(ctx, *stick); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] restaurar sticks:", err)
	}
	if err := dev2.WriteTriggerSettings(ctx, *trigger); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] restaurar triggers:", err)
	}
	if err := dev2.WriteButtonMappings(ctx, *mappings); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] restaurar mappings:", err)
	}
	if err := dev2.WriteTurboSettings(ctx, *turbo); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] restaurar turbo:", err)
	}
	if err := dev2.WriteMotorConfig(ctx, motor); err != nil {
		fmt.Fprintln(os.Stderr, "[persist] restaurar motor:", err)
	}
	stickRestored, _ := dev2.ReadStickSettings(ctx)
	triggerRestored, _ := dev2.ReadTriggerSettings(ctx)
	mapRestored, _ := dev2.ReadButtonMappings(ctx)
	turboRestored, _ := dev2.ReadTurboSettings(ctx)
	motorRestored, _ := dev2.ReadMotorConfig(ctx)
	if stickRestored != nil && triggerRestored != nil && mapRestored != nil && turboRestored != nil {
		restored := bytes.Equal(stickRestored.Raw[:], stick.Raw[:]) &&
			bytes.Equal(triggerRestored.Raw[:], trigger.Raw[:]) &&
			len(mapRestored.Pairs) == len(mappings.Pairs) &&
			len(turboRestored.Keys) == len(turbo.Keys) &&
			motorRestored.ShutdownAfter() == motor.ShutdownAfter()
		for i := 0; restored && i < len(mappings.Pairs); i++ {
			restored = mapRestored.Pairs[i].Output == mappings.Pairs[i].Output
		}
		for i := 0; restored && i < len(turbo.Keys); i++ {
			restored = turboRestored.Keys[i].Mode == turbo.Keys[i].Mode
		}
		fmt.Printf("[persist] restauración verificada: %v\n", restored)
		if restored {
			restoreNeeded = false
		}
	}
	closeDev2()
	if !stickPersistent || !triggerPersistent || !mappingPersistent || !turboPersistent || !motorPersistent {
		fmt.Println("[persist] RESULTADO: al menos una configuración no persistió")
	} else {
		fmt.Println("[persist] RESULTADO: sticks, gatillos, mappings, turbo y shutdown persisten tras reconectar")
	}
}

func runButtonTest(hid *hidpro.Device, duration time.Duration) {
	fmt.Println("\n[botones] pulsa botones y observa los cambios...")
	if hid == nil {
		fmt.Println("[botones] bloqueado: HID no disponible")
		return
	}
	states := collectHID(hid, duration)
	last := ""
	count := 0
	for _, s := range states {
		b := strings.Join(s.buttons, ",")
		if b != last {
			count++
			fmt.Printf("  %s botones=[%s]\n", s.time.Format("15:04:05.000"), b)
			last = b
		}
	}
	fmt.Printf("[botones] %d transiciones\n", count)
}

func runSensorTest(ctx context.Context, dev *golinker.Device, hid *hidpro.Device, duration time.Duration) {
	fmt.Println("\n[sensor] mantén el mando quieto...")
	if hid != nil {
		samples := make([]golinker.SensorFrame, 0, 256)
		deadline := time.After(duration)
		for {
			select {
			case <-deadline:
				goto ready
			case r, ok := <-hid.Reports():
				if !ok {
					goto ready
				}
				if s, ok := parseHIDSensor(r); ok {
					samples = append(samples, s)
				}
			}
		}
	ready:
		if len(samples) >= 10 {
			cal, err := golinker.CalibrateGyro(samples, 4096)
			if err != nil {
				fmt.Println("[sensor] HID:", err)
			} else {
				fmt.Printf("[sensor] HID muestras=%d bias=(%.1f,%.1f,%.1f) sd=(%.2f,%.2f,%.2f) |a|=%.3fg\n",
					cal.Samples, cal.Bias[0], cal.Bias[1], cal.Bias[2], cal.StdDev[0], cal.StdDev[1], cal.StdDev[2], cal.AccelG)
			}
		} else {
			fmt.Printf("[sensor] HID sin muestras 0x30 (recibidas %d)\n", len(samples))
		}
	}
	sensorCtx, cancel := context.WithTimeout(ctx, duration+2*time.Second)
	defer cancel()
	if err := dev.StartSensor(sensorCtx); err != nil {
		fmt.Fprintln(os.Stderr, "[sensor] BLE:", err)
		return
	}
	var bleSamples []golinker.SensorFrame
	deadline := time.After(duration)
	for {
		select {
		case <-deadline:
			goto done
		case s := <-dev.Sensor():
			bleSamples = append(bleSamples, s)
		}
	}
done:
	fmt.Printf("[sensor] BLE 0x5C muestras=%d\n", len(bleSamples))
	if len(bleSamples) >= 10 {
		cal, err := golinker.CalibrateGyro(bleSamples, 4096)
		if err == nil {
			fmt.Printf("[sensor] BLE bias=(%.1f,%.1f,%.1f) sd=(%.2f,%.2f,%.2f)\n",
				cal.Bias[0], cal.Bias[1], cal.Bias[2], cal.StdDev[0], cal.StdDev[1], cal.StdDev[2])
		}
	}
}

func runFourZoneProbe(ctx context.Context, dev *golinker.Device, allowWrite bool) {
	fmt.Println("\n[luces4] probando cuatro zonas RGB aunque el mando anuncie una")
	backup, err := dev.ReadLights(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[luces4] lectura:", err)
		return
	}
	if !allowWrite {
		fmt.Println("[luces4] solo lectura (falta -yes)")
		return
	}
	brightness := 255
	if len(backup) > 0 && backup[0].Brightness > 0 {
		brightness = backup[0].Brightness
	}
	zones := []golinker.Light{
		{Zone: 1, R: 255, G: 0, B: 0, Brightness: brightness, Data4: 0, Data5: 0x80},
		{Zone: 2, R: 0, G: 255, B: 0, Brightness: brightness, Data4: 0, Data5: 0x80},
		{Zone: 3, R: 0, G: 0, B: 255, Brightness: brightness, Data4: 0, Data5: 0x80},
		{Zone: 4, R: 255, G: 255, B: 255, Brightness: brightness, Data4: 0, Data5: 0x80},
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dev.WriteLights(rctx, backup); err != nil {
			fmt.Fprintln(os.Stderr, "[luces4] RESTAURAR:", err)
		} else {
			fmt.Println("[luces4] configuración original restaurada")
		}
	}()
	if err := dev.WriteLights(ctx, zones); err != nil {
		fmt.Fprintln(os.Stderr, "[luces4] escritura:", err)
		return
	}
	got, err := dev.ReadLights(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[luces4] verificación:", err)
	} else {
		fmt.Printf("[luces4] el mando devolvió %d zona(s)\n", len(got))
		for _, l := range got {
			fmt.Printf("  zona=%d rgb=(%d,%d,%d)\n", l.Zone, l.R, l.G, l.B)
		}
	}
	fmt.Println("[luces4] observa si aparecen rojo/verde/azul/blanco separados; se restaura en 6 s")
	time.Sleep(6 * time.Second)
}

func runLightFXTest(ctx context.Context, dev *golinker.Device, allowWrite bool) {
	fmt.Println("\n[lightfx] fijo y respiración a distintas velocidades")
	backup, err := dev.ReadLights(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[lightfx] lectura:", err)
		return
	}
	if !allowWrite || len(backup) == 0 {
		fmt.Println("[lightfx] solo lectura (falta -yes)")
		return
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dev.WriteLights(rctx, backup); err != nil {
			fmt.Fprintln(os.Stderr, "[lightfx] RESTAURAR:", err)
		} else {
			fmt.Println("[lightfx] configuración original restaurada")
		}
	}()
	apply := func(label string, breathing bool, speed int, wait time.Duration) {
		l := backup[0]
		l.R, l.G, l.B = 255, 0, 0
		l.SetBreathing(breathing)
		l.SetSpeed(speed)
		if err := dev.WriteLights(ctx, []golinker.Light{l}); err != nil {
			fmt.Fprintf(os.Stderr, "[lightfx] %s: %v\n", label, err)
			return
		}
		fmt.Printf("[lightfx] %s (speed=%d, breath=%v) %s\n", label, speed, breathing, wait)
		time.Sleep(wait)
	}
	const stage = 5 * time.Second
	apply("rojo fijo", false, 0, stage)
	apply("respiración lenta", true, 8, stage)
	apply("respiración media", true, 128, stage)
	apply("respiración rápida", true, 512, stage)
	apply("respiración máxima", true, 2047, stage)
}

func runLightSpeedTest(ctx context.Context, dev *golinker.Device, allowWrite bool, speed int, label string) {
	fmt.Printf("\n[light] rojo con respiración a velocidad %s (%d) durante 15 s\n", label, speed)
	backup, err := dev.ReadLights(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[light] lectura:", err)
		return
	}
	if !allowWrite || len(backup) == 0 {
		fmt.Println("[light] solo lectura (falta -yes)")
		return
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dev.WriteLights(rctx, backup); err != nil {
			fmt.Fprintln(os.Stderr, "[light] RESTAURAR:", err)
		} else {
			fmt.Println("[light] configuración original restaurada")
		}
	}()
	l := backup[0]
	l.R, l.G, l.B = 255, 0, 0
	l.SetBreathing(true)
	l.SetSpeed(speed)
	if err := dev.WriteLights(ctx, []golinker.Light{l}); err != nil {
		fmt.Fprintln(os.Stderr, "[light] escritura:", err)
		return
	}
	got, err := dev.ReadLights(ctx)
	if err == nil && len(got) > 0 {
		fmt.Printf("[light] verificado rgb=(%d,%d,%d) speed=%d breath=%v data4=%02x data5=%02x\n",
			got[0].R, got[0].G, got[0].B, got[0].Speed, got[0].Breathing, got[0].Data4, got[0].Data5)
	}
	time.Sleep(15 * time.Second)
}

func runMotorTest(ctx context.Context, dev *golinker.Device, caps *golinker.Capabilities, allowWrite bool, activate bool) {
	fmt.Println("\n[motores]")
	backup, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[motores] lectura:", err)
		return
	}
	fmt.Printf("[motores] actual L=%d R=%d LQ=%d RQ=%d off=%x\n", backup.Left, backup.Right, backup.LeftShock, backup.RightShock, backup.OffTimes)
	if !allowWrite {
		fmt.Println("[motores] solo lectura (falta -yes)")
		return
	}
	writeAndCheck := func(label string, m golinker.MotorConfig) bool {
		if err := dev.WriteMotorConfig(ctx, m); err != nil {
			fmt.Fprintf(os.Stderr, "[motores] %s escritura: %v\n", label, err)
			return false
		}
		got, err := dev.ReadMotorConfig(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[motores] %s verificación: %v\n", label, err)
			return false
		}
		fmt.Printf("[motores] %s -> L=%d R=%d LQ=%d RQ=%d\n", label, got.Left, got.Right, got.LeftShock, got.RightShock)
		return true
	}
	pulse := func(label string) {
		if !activate {
			fmt.Printf("[motores] %s: sin activación (modo sin HID)\n", label)
			return
		}
		fmt.Printf("[motores] %s: pulso fuerte 1400ms\n", label)
		if err := dev.Rumble(ctx, 1, 1, 1400*time.Millisecond); err != nil {
			fmt.Fprintf(os.Stderr, "[motores] %s activación: %v\n", label, err)
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dev.WriteMotorConfig(rctx, backup); err != nil {
			fmt.Fprintln(os.Stderr, "[motores] RESTAURAR:", err)
		} else {
			fmt.Println("[motores] configuración original restaurada")
		}
	}()

	// Bajar la potencia de los cuatro motores progresivamente.
	for _, level := range []int{200, 150, 100, 50, 0} {
		m := backup
		m.Left, m.Right, m.LeftShock, m.RightShock = level, level, level, level
		if !writeAndCheck(fmt.Sprintf("todos=%d", level), m) {
			return
		}
		pulse(fmt.Sprintf("todos=%d", level))
	}

	// Todos al máximo y después apagar uno por uno para identificar cada motor.
	const on = 220
	all := backup
	all.Left, all.Right, all.LeftShock, all.RightShock = on, on, on, on
	if !writeAndCheck("todos=220", all) {
		return
	}
	pulse("todos encendidos")
	tests := []struct {
		name string
		set  func(*golinker.MotorConfig)
	}{
		{"L apagado", func(m *golinker.MotorConfig) { m.Left = 0 }},
		{"R apagado", func(m *golinker.MotorConfig) { m.Right = 0 }},
		{"LQ apagado", func(m *golinker.MotorConfig) { m.LeftShock = 0 }},
		{"RQ apagado", func(m *golinker.MotorConfig) { m.RightShock = 0 }},
	}
	for _, tc := range tests {
		m := all
		tc.set(&m)
		if !writeAndCheck(tc.name, m) {
			return
		}
		pulse(tc.name)
	}
	off := all
	off.Left, off.Right, off.LeftShock, off.RightShock = 0, 0, 0, 0
	if writeAndCheck("todos apagados", off) {
		pulse("todos apagados")
	}

	// L+LQ form the left side and R+RQ the right side. Turning off only one
	// motor of a pair leaves the other one vibrating.
	sideTests := []struct {
		name string
		set  func(*golinker.MotorConfig)
	}{
		{"lado izquierdo apagado (L+LQ)", func(m *golinker.MotorConfig) { m.Left, m.LeftShock = 0, 0 }},
		{"lado derecho apagado (R+RQ)", func(m *golinker.MotorConfig) { m.Right, m.RightShock = 0, 0 }},
	}
	for _, tc := range sideTests {
		m := all
		tc.set(&m)
		if !writeAndCheck(tc.name, m) {
			return
		}
		pulse(tc.name)
	}

	// One motor at a time: this isolates the four physical motors.
	soloTests := []struct {
		name string
		set  func(*golinker.MotorConfig)
	}{
		{"solo L", func(m *golinker.MotorConfig) { m.Left = on }},
		{"solo LQ", func(m *golinker.MotorConfig) { m.LeftShock = on }},
		{"solo R", func(m *golinker.MotorConfig) { m.Right = on }},
		{"solo RQ", func(m *golinker.MotorConfig) { m.RightShock = on }},
	}
	for _, tc := range soloTests {
		m := backup
		m.Left, m.Right, m.LeftShock, m.RightShock = 0, 0, 0, 0
		tc.set(&m)
		if !writeAndCheck(tc.name, m) {
			return
		}
		pulse(tc.name)
	}
}

func runLightTest(ctx context.Context, dev *golinker.Device, caps *golinker.Capabilities, allowWrite bool) func() {
	fmt.Println("\n[luces]")
	backup, err := dev.ReadLights(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[luces] lectura:", err)
		return nil
	}
	for _, l := range backup {
		fmt.Printf("[luces] zona=%d rgb=(%d,%d,%d) brillo=%d speed=%d breath=%v raw=%02x/%02x\n",
			l.Zone, l.R, l.G, l.B, l.Brightness, l.Speed, l.Breathing, l.Data4, l.Data5)
	}
	if !allowWrite || len(backup) == 0 {
		if !allowWrite {
			fmt.Println("[luces] solo lectura (falta -yes)")
		}
		return nil
	}
	test := append([]golinker.Light(nil), backup...)
	test[0].R, test[0].G, test[0].B = 255, 0, 0
	if test[0].Brightness == 0 {
		test[0].Brightness = 255
	}
	if err := dev.WriteLights(ctx, test); err != nil {
		fmt.Fprintln(os.Stderr, "[luces] escritura:", err)
		return nil
	}
	got, err := dev.ReadLights(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[luces] verificación:", err)
	} else {
		fmt.Printf("[luces] verificado zona1 rgb=(%d,%d,%d) brillo=%d\n", got[0].R, got[0].G, got[0].B, got[0].Brightness)
	}
	fmt.Println("[luces] LED en ROJO; se mantendrá así durante la prueba de motores y se restaurará al final")
	return func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := dev.WriteLights(rctx, backup); err != nil {
			fmt.Fprintln(os.Stderr, "[luces] RESTAURAR:", err)
		} else {
			fmt.Println("[luces] configuración original restaurada")
		}
	}
}

func runMacroTest(ctx context.Context, dev *golinker.Device, hid *hidpro.Device, caps *golinker.Capabilities, slot int, layoutText string, allowWrite bool, capture time.Duration) {
	fmt.Println("\n[macros]")
	var layout golinker.MacroLayout
	var err error
	if strings.EqualFold(strings.TrimSpace(layoutText), "auto") {
		layout, err = dev.ReadMacroLayout(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "[macros] no se pudo leer el layout real:", err)
			return
		}
	} else {
		layout, err = parseLayout(layoutText)
		if err != nil {
			fmt.Fprintln(os.Stderr, "[macros] layout:", err)
			return
		}
	}
	names := make([]string, len(layout))
	for i, k := range layout {
		names[i] = keyName(k)
	}
	fmt.Printf("[macros] layout real (%d columnas): %s\n", len(layout), strings.Join(names, ","))
	if hid == nil {
		fmt.Println("[macros] bloqueado: se necesita HID para comprobar los botones")
		return
	}
	if caps != nil && (slot < 0 || slot >= len(caps.Macros) || !caps.Macros[slot]) {
		fmt.Printf("[macros] slot %s no anunciado por el mando\n", golinker.MacroSlotName(slot))
		return
	}
	backupRaw, err := dev.ReadMacroRaw(ctx, slot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[macros] lectura %s: %v\n", golinker.MacroSlotName(slot), err)
		return
	}
	fmt.Printf("[macros] backup %s: %s\n", golinker.MacroSlotName(slot), hex.EncodeToString(backupRaw))
	if !allowWrite {
		fmt.Println("[macros] solo lectura (falta -yes)")
		return
	}
	m := golinker.Macro{
		Slot: slot,
		Loop: 500 * time.Millisecond,
		Steps: []golinker.MacroStep{
			{Duration: 400 * time.Millisecond, Buttons: []golinker.KeyCode{golinker.KeyA}},
			{Duration: 400 * time.Millisecond},
			{Duration: 400 * time.Millisecond, Buttons: []golinker.KeyCode{golinker.KeyB}},
			{Duration: 400 * time.Millisecond},
			{Duration: 100 * time.Millisecond},
		},
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := dev.WriteMacroRaw(rctx, slot, trimMacroRecord(backupRaw)); err != nil {
			fmt.Fprintln(os.Stderr, "[macros] RESTAURAR:", err)
		}
	}()
	if err := dev.WriteMacro(ctx, m, layout); err != nil {
		fmt.Fprintln(os.Stderr, "[macros] escritura:", err)
		return
	}
	raw, err := dev.ReadMacroRaw(ctx, slot)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[macros] verificación lectura:", err)
		return
	}
	fmt.Printf("[macros] readback raw (%d): %s\n", len(raw), hex.EncodeToString(raw))
	readback, err := golinker.ParseMacro(raw, layout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[macros] verificación parse:", err)
		return
	}
	fmt.Printf("[macros] escrito en %s; readback steps=%d\n", golinker.MacroSlotName(slot), len(readback.Steps))
	fmt.Printf("[macros] mantén pulsado %s durante 1-2 segundos (%s)...\n", golinker.MacroSlotName(slot), capture)
	states := collectHID(hid, capture)
	var seenA, seenB bool
	var transitions []hidState
	lastButtons := ""
	for _, s := range states {
		if hasButton(s, "A") {
			seenA = true
		}
		if seenA && hasButton(s, "B") {
			seenB = true
		}
		b := strings.Join(s.buttons, ",")
		if b != lastButtons {
			transitions = append(transitions, s)
			lastButtons = b
		}
	}
	fmt.Printf("[macros] observado A=%v B=%v (reportes=%d, transiciones=%d)\n", seenA, seenB, len(states), len(transitions))
	if !seenA || !seenB {
		for i, s := range transitions {
			if i >= 20 {
				break
			}
			fmt.Printf("  %s botones=%v\n", s.time.Format("15:04:05.000"), s.buttons)
		}
	}
}

func trimMacroRecord(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte{2, 0, 0}
	}
	total := int(raw[0])
	if total >= 2 && 3+total <= len(raw) {
		return append([]byte(nil), raw[:3+total]...)
	}
	return raw
}

func collectHID(hid *hidpro.Device, duration time.Duration) []hidState {
	deadline := time.After(duration)
	var out []hidState
	for {
		select {
		case <-deadline:
			return out
		case r, ok := <-hid.Reports():
			if !ok {
				return out
			}
			if s, ok := parseHIDState(r); ok {
				out = append(out, s)
			}
		}
	}
}

func parseHIDSensor(r hidpro.Report) (golinker.SensorFrame, bool) {
	if len(r.Data) < 25 || (r.Data[0] != 0x30) {
		return golinker.SensorFrame{}, false
	}
	var s golinker.SensorFrame
	s.Time = r.Time
	for i := 0; i < 3; i++ {
		s.Accel[i] = int16(uint16(r.Data[13+i*2]) | uint16(r.Data[14+i*2])<<8)
		s.Gyro[i] = int16(uint16(r.Data[19+i*2]) | uint16(r.Data[20+i*2])<<8)
	}
	return s, true
}

func parseHIDState(r hidpro.Report) (hidState, bool) {
	if len(r.Data) < 12 || (r.Data[0] != 0x30 && r.Data[0] != 0x3f) {
		return hidState{}, false
	}
	s := hidState{time: r.Time, id: r.Data[0]}
	if len(r.Data) >= 12 {
		// HID gamepad report: two packed 12-bit stick axes.
		s.sticks[0] = int16(r.Data[6]) | int16(r.Data[7]&0x0f)<<8
		s.sticks[1] = int16(r.Data[7]>>4) | int16(r.Data[8])<<4
		s.sticks[2] = int16(r.Data[9]) | int16(r.Data[10]&0x0f)<<8
		s.sticks[3] = int16(r.Data[10]>>4) | int16(r.Data[11])<<4
	}
	b := r.Data[3:6]
	bits := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
	add := func(mask uint32, name string) {
		if bits&mask != 0 {
			s.buttons = append(s.buttons, name)
		}
	}
	// Observed HID gamepad report: byte 3 has B,A,Y,X,SR,SL,R,ZR.
	add(1<<2, "B")
	add(1<<3, "A")
	add(1<<0, "Y")
	add(1<<1, "X")
	add(1<<6, "RB")
	add(1<<7, "RT")
	add(1<<8, "-")
	add(1<<9, "+")
	add(1<<10, "R3")
	add(1<<11, "L3")
	add(1<<12, "HOME")
	add(1<<13, "CAPTURE")
	add(1<<16, "DPAD_DOWN")
	add(1<<17, "DPAD_RIGHT")
	add(1<<18, "DPAD_LEFT")
	add(1<<19, "DPAD_UP")
	if r.Data[0] == 0x30 && len(r.Data) >= 25 {
		for i := 0; i < 3; i++ {
			s.accel[i] = int16(uint16(r.Data[13+i*2]) | uint16(r.Data[14+i*2])<<8)
			s.gyro[i] = int16(uint16(r.Data[19+i*2]) | uint16(r.Data[20+i*2])<<8)
		}
	}
	return s, true
}

func hasButton(s hidState, name string) bool {
	for _, b := range s.buttons {
		if b == name {
			return true
		}
	}
	return false
}

func parseLayout(text string) (golinker.MacroLayout, error) {
	var out golinker.MacroLayout
	for _, part := range strings.Split(text, ",") {
		name := strings.ToUpper(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		key, ok := keyByName[name]
		if !ok {
			return nil, fmt.Errorf("tecla desconocida %q", name)
		}
		out = append(out, key)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("layout vacío")
	}
	return out, nil
}

var keyByName = map[string]golinker.KeyCode{
	"A": golinker.KeyA, "B": golinker.KeyB, "X": golinker.KeyX, "Y": golinker.KeyY,
	"LB": golinker.KeyLB, "RB": golinker.KeyRB, "LT": golinker.KeyLT, "RT": golinker.KeyRT,
	"L3": golinker.KeyL3, "R3": golinker.KeyR3, "SELECT": golinker.KeySelect, "START": golinker.KeyStart,
	"HOME": golinker.KeyHome, "L3D": golinker.KeyL3D, "R3D": golinker.KeyR3D,
	"DPAD_UP": golinker.KeyDpadUp, "DPAD_DOWN": golinker.KeyDpadDown,
	"DPAD_LEFT": golinker.KeyDpadLeft, "DPAD_RIGHT": golinker.KeyDpadRight,
	"L4": golinker.KeyL4, "R4": golinker.KeyR4, "L5": golinker.KeyL5, "R5": golinker.KeyR5,
	"ML": golinker.KeyML, "MR": golinker.KeyMR,
}

func keyName(k golinker.KeyCode) string {
	for name, v := range keyByName {
		if v == k {
			return name
		}
	}
	return fmt.Sprintf("0x%02x", uint16(k))
}

func waitEnter(msg string) {
	fmt.Print(msg)
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
