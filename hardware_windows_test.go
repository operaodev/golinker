package golinker

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/operaodev/golinker/internal/hidpro"
	"github.com/operaodev/golinker/internal/xinput"
	"tinygo.org/x/bluetooth"
)

type testBLETransport struct {
	notify chan []byte
	write  bluetooth.DeviceCharacteristic
	dev    bluetooth.Device
}

func (t *testBLETransport) Write(ctx context.Context, wire []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if _, err := t.write.Write(wire); err == nil {
		return nil
	}
	_, err := t.write.WriteWithoutResponse(wire)
	return err
}

func (t *testBLETransport) Notifications() <-chan []byte { return t.notify }
func (t *testBLETransport) Close() error {
	return t.dev.Disconnect()
}

func (t *testBLETransport) onNotify(buf []byte) {
	raw := append([]byte(nil), buf...)
	select {
	case t.notify <- raw:
	default:
	}
}

func findHardwareDevice(name string, duration time.Duration) (string, error) {
	adapter := bluetooth.DefaultAdapter
	if err := adapter.Enable(); err != nil {
		return "", fmt.Errorf("bluetooth enable: %w", err)
	}
	type match struct {
		address string
		rssi    int16
	}
	var mu sync.Mutex
	best := match{rssi: -32768}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		timer := time.NewTimer(duration)
		defer timer.Stop()
		<-timer.C
		once.Do(func() { _ = adapter.StopScan() })
	}()
	err := adapter.Scan(func(_ *bluetooth.Adapter, r bluetooth.ScanResult) {
		if !strings.EqualFold(strings.TrimSpace(r.LocalName()), strings.TrimSpace(name)) {
			return
		}
		mu.Lock()
		first := best.address == ""
		if first || r.RSSI > best.rssi {
			best = match{address: r.Address.String(), rssi: r.RSSI}
		}
		mu.Unlock()
		if first {
			once.Do(func() { _ = adapter.StopScan() })
		}
	})
	once.Do(func() { _ = adapter.StopScan() })
	<-done
	if err != nil && !strings.Contains(err.Error(), "scanning") {
		return "", fmt.Errorf("BLE scan: %w", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if best.address == "" {
		return "", fmt.Errorf("BLE device named %q not found", name)
	}
	return best.address, nil
}

func openHardwareBLE(t *testing.T, address string) *testBLETransport {
	t.Helper()
	var last error
	for attempt := 1; attempt <= 10; attempt++ {
		tr, err := tryOpenHardwareBLE(address)
		if err == nil {
			return tr
		}
		last = err
		time.Sleep(time.Second)
	}
	t.Fatalf("open BLE %s: %v", address, last)
	return nil
}

func tryOpenHardwareBLE(address string) (*testBLETransport, error) {
	mac, err := bluetooth.ParseMAC(address)
	if err != nil {
		return nil, fmt.Errorf("invalid BLE address %q: %w", address, err)
	}
	adapter := bluetooth.DefaultAdapter
	if err := adapter.Enable(); err != nil {
		return nil, fmt.Errorf("bluetooth enable: %w", err)
	}
	dev, err := adapter.Connect(bluetooth.Address{MACAddress: bluetooth.NewMACAddress(mac, false)}, bluetooth.ConnectionParams{})
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", address, err)
	}
	svcUUID, _ := bluetooth.ParseUUID(ServiceUUID)
	services, err := dev.DiscoverServices([]bluetooth.UUID{svcUUID})
	if err != nil || len(services) == 0 {
		_ = dev.Disconnect()
		return nil, fmt.Errorf("KeyLinker service not found: %w", err)
	}
	writeUUID, _ := bluetooth.ParseUUID(WriteCharUUID)
	notifyUUID, _ := bluetooth.ParseUUID(NotifyCharUUID)
	chars, err := services[0].DiscoverCharacteristics([]bluetooth.UUID{writeUUID, notifyUUID})
	if err != nil {
		_ = dev.Disconnect()
		return nil, fmt.Errorf("discover characteristics: %w", err)
	}
	tr := &testBLETransport{notify: make(chan []byte, 128), dev: dev}
	for _, ch := range chars {
		switch strings.ToLower(ch.UUID().String()) {
		case WriteCharUUID:
			tr.write = ch
		case NotifyCharUUID:
			if err := ch.EnableNotifications(tr.onNotify); err != nil {
				_ = dev.Disconnect()
				return nil, fmt.Errorf("enable notifications: %w", err)
			}
		}
	}
	if tr.write.UUID().String() == "" {
		_ = dev.Disconnect()
		return nil, fmt.Errorf("write characteristic missing")
	}
	return tr, nil
}

func openHardwareDevice(t *testing.T, address string, opts ...Option) (*Device, func()) {
	t.Helper()
	var last error
	for attempt := 1; attempt <= 4; attempt++ {
		ble := openHardwareBLE(t, address)
		dev, err := Open(context.Background(), ble, opts...)
		if err == nil {
			return dev, func() {
				_ = dev.Close()
				_ = ble.Close()
			}
		}
		_ = ble.Close()
		last = err
		time.Sleep(700 * time.Millisecond)
	}
	t.Fatalf("open KeyLinker device: %v", last)
	return nil, nil
}

var testEnvKeys = map[string]string{
	"services":   "GOLINKER_TEST_SERVICES",
	"info":       "GOLINKER_TEST_INFO",
	"analog":     "GOLINKER_TEST_ANALOG",
	"mappings":   "GOLINKER_TEST_MAPPINGS",
	"turbo":      "GOLINKER_TEST_TURBO",
	"other":      "GOLINKER_TEST_OTHER",
	"sensor":     "GOLINKER_TEST_SENSOR",
	"buttons":    "GOLINKER_TEST_BUTTONS",
	"lights":     "GOLINKER_TEST_LIGHTS",
	"motors":     "GOLINKER_TEST_MOTORS",
	"macros":     "GOLINKER_TEST_MACROS",
	"persist":    "GOLINKER_TEST_PERSIST",
	"lights4":    "GOLINKER_TEST_LIGHTS4",
	"lightfx":    "GOLINKER_TEST_LIGHTFX",
	"sticks":     "GOLINKER_TEST_STICKS",
	"triggers":   "GOLINKER_TEST_TRIGGERS",
	"gyromotion": "GOLINKER_TEST_GYROMOTION",
}

func loadTestDotEnv(paths ...string) {
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key, value = strings.TrimSpace(key), strings.TrimSpace(value)
			if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'')) {
				value = value[1 : len(value)-1]
			}
			if key != "" && os.Getenv(key) == "" {
				_ = os.Setenv(key, value)
			}
		}
		scanErr := scanner.Err()
		_ = f.Close()
		if scanErr != nil {
			continue
		}
	}
}

func testEnvBool(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return v
}

func testEnabled(name string) bool {
	key, ok := testEnvKeys[name]
	return ok && testEnvBool(key, false)
}

func hardwareInputDuration() time.Duration {
	seconds := 10
	if raw := strings.TrimSpace(os.Getenv("GOLINKER_INPUT_SECONDS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			seconds = v
		}
	}
	return time.Duration(seconds) * time.Second
}

func requireMotion() bool {
	return testEnvBool("GOLINKER_REQUIRE_MOTION", false)
}

func hardwareContext(t *testing.T) (context.Context, string, bool) {
	t.Helper()
	loadTestDotEnv(".env")
	if !testEnvBool("GOLINKER_HARDWARE", false) {
		t.Skip("GOLINKER_HARDWARE=false")
	}
	address := strings.TrimSpace(os.Getenv("GOLINKER_DEVICE_ADDRESS"))
	name := strings.TrimSpace(os.Getenv("GOLINKER_DEVICE_NAME"))
	if name == "" && address == "" {
		t.Fatal("set GOLINKER_DEVICE_NAME or GOLINKER_DEVICE_ADDRESS")
	}
	if name != "" {
		scan := 10 * time.Second
		if raw := os.Getenv("GOLINKER_SCAN_TIMEOUT"); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil {
				scan = d
			}
		}
		t.Logf("scanning BLE device %q", name)
		found, err := findHardwareDevice(name, scan)
		if err == nil {
			address = found
		} else if address == "" {
			t.Fatalf("find device: %v", err)
		} else {
			t.Logf("name scan failed (%v); using address fallback %s", err, address)
		}
	}
	writes := testEnvBool("GOLINKER_ALLOW_WRITES", false)
	return context.Background(), address, writes
}

func openHardwareHID(t *testing.T) *hidpro.Device {
	t.Helper()
	if testEnvBool("GOLINKER_DISABLE_HID", false) {
		return nil
	}
	hid, err := hidpro.OpenGamepad()
	if err != nil {
		t.Logf("HID service not present: %v", err)
		return nil
	}
	t.Logf("HID service connected: %04x:%04x input=%d output=%d", hid.VendorID, hid.ProductID, hid.InputLen, hid.OutputLen)
	t.Cleanup(func() { _ = hid.Close() })
	if err := hid.EnableIMUAndRumble(); err != nil {
		t.Logf("HID init subcommands: %v", err)
	}
	return hid
}

func openHardwareXInput(t *testing.T) *xinput.Device {
	t.Helper()
	if testEnvBool("GOLINKER_DISABLE_XINPUT", false) {
		return nil
	}
	xpad, err := xinput.Open()
	if err != nil {
		t.Logf("XInput service not present: %v", err)
		return nil
	}
	return xpad
}

type hidActivator struct{ dev *hidpro.Device }

func (a hidActivator) Rumble(ctx context.Context, left, right float64, d time.Duration) error {
	return a.dev.Rumble(left, right, d)
}

type xinputActivator struct{ dev *xinput.Device }

func (a xinputActivator) Rumble(ctx context.Context, left, right float64, d time.Duration) error {
	return a.dev.Rumble(left, right, d)
}

func TestHardware(t *testing.T) {
	ctx, address, writes := hardwareContext(t)
	ble := openHardwareBLE(t, address)
	hid := openHardwareHID(t)
	xpad := openHardwareXInput(t)
	var opts []Option
	if xpad != nil {
		opts = append(opts, WithActivator(xinputActivator{dev: xpad}))
	} else if hid != nil {
		opts = append(opts, WithActivator(hidActivator{dev: hid}))
	}
	dev, err := Open(ctx, ble, opts...)
	if err != nil {
		_ = ble.Close()
		t.Fatalf("open KeyLinker device: %v", err)
	}
	defer func() {
		_ = dev.Close()
		_ = ble.Close()
	}()
	info, err := dev.Info(ctx)
	if err != nil {
		t.Fatalf("device info: %v", err)
	}
	caps, err := dev.Capabilities(ctx)
	if err != nil {
		t.Fatalf("capabilities: %v", err)
	}
	t.Logf("device VID=%s PID=%s fw=%s info.sensor=%v feature.sensor=%v motors=%d lights=%d macros=%d",
		info.VID, info.PID, info.Version, info.Sensor, caps.Sensor, caps.MotorCount, caps.LightZones, caps.MacroSlots)

	if testEnabled("services") {
		t.Run("services", func(t *testing.T) { testServices(t, hid, xpad, info, caps) })
	}
	if testEnabled("info") {
		t.Run("info", func(t *testing.T) {
			t.Logf("info=%+v", *info)
			t.Logf("capabilities=%+v", *caps)
		})
	}
	if testEnabled("analog") {
		t.Run("analog", func(t *testing.T) { testAnalogSettings(t, ctx, dev, writes) })
	}
	if testEnabled("mappings") {
		t.Run("mappings", func(t *testing.T) { testMappings(t, ctx, dev, writes) })
	}
	if testEnabled("turbo") {
		t.Run("turbo", func(t *testing.T) { testTurbo(t, ctx, dev, writes) })
	}
	if testEnabled("other") {
		t.Run("other", func(t *testing.T) { testOther(t, ctx, dev, writes) })
	}
	if testEnabled("sensor") {
		t.Run("sensor", func(t *testing.T) { testSensor(t, ctx, dev, hid) })
	}
	if testEnabled("sticks") {
		t.Run("sticks", func(t *testing.T) { testSticks(t, hid, xpad) })
	}
	if testEnabled("triggers") {
		t.Run("triggers", func(t *testing.T) { testTriggers(t, xpad) })
	}
	if testEnabled("gyromotion") {
		t.Run("gyromotion", func(t *testing.T) { testGyroMotion(t, hid) })
	}
	if testEnabled("buttons") {
		t.Run("buttons", func(t *testing.T) { testButtons(t, hid) })
	}
	if testEnabled("lights") {
		t.Run("lights", func(t *testing.T) { testLights(t, ctx, dev, writes) })
	}
	if testEnabled("motors") {
		t.Run("motors", func(t *testing.T) { testMotors(t, ctx, dev, writes) })
	}
	if testEnabled("macros") {
		t.Run("macros", func(t *testing.T) { testMacros(t, ctx, dev, hid, caps, writes) })
	}
	if testEnabled("lights4") {
		t.Run("lights4", func(t *testing.T) { testLights4(t, ctx, dev, writes) })
	}
	if testEnabled("lightfx") {
		t.Run("lightfx", func(t *testing.T) { testLightFX(t, ctx, dev, writes) })
	}
}

func TestHardwarePersistence(t *testing.T) {
	if !testEnabled("persist") {
		t.Skip("GOLINKER_TEST_PERSIST=false")
	}
	ctx, address, writes := hardwareContext(t)
	if !writes {
		t.Skip("GOLINKER_ALLOW_WRITES=false")
	}
	time.Sleep(2 * time.Second)
	dev, closeDev := openHardwareDevice(t, address)
	stick, err := dev.ReadStickSettings(ctx)
	if err != nil {
		closeDev()
		t.Fatal(err)
	}
	trigger, err := dev.ReadTriggerSettings(ctx)
	if err != nil {
		closeDev()
		t.Fatal(err)
	}
	mappings, err := dev.ReadButtonMappings(ctx)
	if err != nil {
		closeDev()
		t.Fatal(err)
	}
	turbo, err := dev.ReadTurboSettings(ctx)
	if err != nil {
		closeDev()
		t.Fatal(err)
	}
	motor, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		closeDev()
		t.Fatal(err)
	}
	describeSettings(t, stick, trigger)
	t.Logf("mappings=%d turbo speed=%d shutdown=%s", len(mappings.Pairs), turbo.Speed, motor.ShutdownAfter())

	modifiedStick := *stick
	modifiedStick.Left.InvertX = !modifiedStick.Left.InvertX
	modifiedTrigger := *trigger
	modifiedTrigger.Swap = !modifiedTrigger.Swap
	modifiedMappings := *mappings
	modifiedMappings.Pairs = append([]ButtonMapping(nil), mappings.Pairs...)
	if len(modifiedMappings.Pairs) > 0 {
		out := KeyX
		if modifiedMappings.Pairs[0].Output == KeyX {
			out = KeyY
		}
		modifiedMappings.Pairs[0].Output = out
	}
	modifiedTurbo := *turbo
	modifiedTurbo.Speed++
	modifiedTurbo.Keys = append([]TurboKey(nil), turbo.Keys...)
	if len(modifiedTurbo.Keys) > 0 {
		modifiedTurbo.Keys[0].Mode = TurboManual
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
		rctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		d, closeR := openHardwareDevice(t, address)
		defer closeR()
		_ = d.WriteStickSettings(rctx, *stick)
		_ = d.WriteTriggerSettings(rctx, *trigger)
		_ = d.WriteButtonMappings(rctx, *mappings)
		_ = d.WriteTurboSettings(rctx, *turbo)
		_ = d.WriteMotorConfig(rctx, motor)
		t.Log("emergency restore sent")
	}()

	if err := dev.WriteStickSettings(ctx, modifiedStick); err != nil {
		closeDev()
		t.Fatal(err)
	}
	if err := dev.WriteTriggerSettings(ctx, modifiedTrigger); err != nil {
		closeDev()
		t.Fatal(err)
	}
	if err := dev.WriteButtonMappings(ctx, modifiedMappings); err != nil {
		closeDev()
		t.Fatal(err)
	}
	if err := dev.WriteTurboSettings(ctx, modifiedTurbo); err != nil {
		closeDev()
		t.Fatal(err)
	}
	if err := dev.WriteMotorConfig(ctx, modifiedMotor); err != nil {
		closeDev()
		t.Fatal(err)
	}
	closeDev()

	dev2, closeDev2 := openHardwareDevice(t, address)
	stickAfter, err := dev2.ReadStickSettings(ctx)
	if err != nil {
		closeDev2()
		t.Fatal(err)
	}
	triggerAfter, err := dev2.ReadTriggerSettings(ctx)
	if err != nil {
		closeDev2()
		t.Fatal(err)
	}
	mappingAfter, err := dev2.ReadButtonMappings(ctx)
	if err != nil {
		closeDev2()
		t.Fatal(err)
	}
	turboAfter, err := dev2.ReadTurboSettings(ctx)
	if err != nil {
		closeDev2()
		t.Fatal(err)
	}
	motorAfter, err := dev2.ReadMotorConfig(ctx)
	if err != nil {
		closeDev2()
		t.Fatal(err)
	}
	stickOK := bytes.Equal(stickAfter.Raw[:], modifiedStick.Encode())
	triggerOK := bytes.Equal(triggerAfter.Raw[:], modifiedTrigger.Encode())
	mappingOK := len(mappingAfter.Pairs) > 0 && mappingAfter.Pairs[0].Output == modifiedMappings.Pairs[0].Output
	turboOK := turboAfter.Speed == modifiedTurbo.Speed && len(turboAfter.Keys) > 0 && turboAfter.Keys[0].Mode == modifiedTurbo.Keys[0].Mode
	motorOK := motorAfter.ShutdownAfter() == modifiedMotor.ShutdownAfter()
	t.Logf("after reconnect: sticks=%v triggers=%v mappings=%v turbo=%v shutdown=%v", stickOK, triggerOK, mappingOK, turboOK, motorOK)

	_ = dev2.WriteStickSettings(ctx, *stick)
	_ = dev2.WriteTriggerSettings(ctx, *trigger)
	_ = dev2.WriteButtonMappings(ctx, *mappings)
	_ = dev2.WriteTurboSettings(ctx, *turbo)
	_ = dev2.WriteMotorConfig(ctx, motor)
	stickRestored, _ := dev2.ReadStickSettings(ctx)
	triggerRestored, _ := dev2.ReadTriggerSettings(ctx)
	mappingRestored, _ := dev2.ReadButtonMappings(ctx)
	turboRestored, _ := dev2.ReadTurboSettings(ctx)
	motorRestored, _ := dev2.ReadMotorConfig(ctx)
	restored := stickRestored != nil && triggerRestored != nil && mappingRestored != nil && turboRestored != nil &&
		bytes.Equal(stickRestored.Raw[:], stick.Raw[:]) &&
		bytes.Equal(triggerRestored.Raw[:], trigger.Raw[:]) &&
		mappingRestored.Pairs[0].Output == mappings.Pairs[0].Output &&
		turboRestored.Speed == turbo.Speed &&
		motorRestored.ShutdownAfter() == motor.ShutdownAfter()
	closeDev2()
	if restored {
		restoreNeeded = false
	}
	t.Logf("restore verified=%v", restored)

	if !stickOK || !triggerOK || !mappingOK || !turboOK || !motorOK {
		t.Fatal("one or more persistent settings did not survive reconnect")
	}
	if !restored {
		t.Fatal("persistent settings were not restored")
	}
}

func testServices(t *testing.T, hid *hidpro.Device, xpad *xinput.Device, info *DeviceInfo, caps *Capabilities) {
	t.Log("config.gatt: KeyLinker d7f010e0")
	t.Logf("device.info: VID=%s PID=%s fw=%s sensor=%v", info.VID, info.PID, info.Version, info.Sensor)
	t.Logf("feature.block: sensor=%v motors=%d lights=%d macros=%d", caps.Sensor, caps.MotorCount, caps.LightZones, caps.MacroSlots)
	if hid != nil {
		reports := map[byte]bool{}
		deadline := time.After(1500 * time.Millisecond)
	loop:
		for {
			select {
			case <-deadline:
				break loop
			case r, ok := <-hid.Reports():
				if !ok {
					break loop
				}
				if len(r.Data) > 0 {
					reports[r.Data[0]] = true
				}
			}
		}
		var ids []string
		for id := range reports {
			ids = append(ids, fmt.Sprintf("0x%02x", id))
		}
		sort.Strings(ids)
		t.Logf("input.hid: %04x:%04x reports=%s", hid.VendorID, hid.ProductID, strings.Join(ids, ","))
		if reports[0x30] {
			t.Log("imu.source: HID 0x30")
		} else if reports[0x3f] {
			t.Log("imu.source: none (HID 0x3F)")
		}
	} else {
		t.Log("input.hid: not present")
	}
	if xpad != nil {
		t.Logf("input.xinput: controller #%d", xpad.Index)
	} else {
		t.Log("input.xinput: not present")
	}
}

func describeSettings(t *testing.T, stick *StickSettings, trigger *TriggerSettings) {
	t.Logf("sticks raw=%x left={c=%d r=%d curve=%x invX=%v invY=%v} right={c=%d r=%d curve=%x invX=%v invY=%v} swap=%v",
		stick.Raw, stick.Left.Center, stick.Left.Range, stick.Left.Curve, stick.Left.InvertX, stick.Left.InvertY,
		stick.Right.Center, stick.Right.Range, stick.Right.Curve, stick.Right.InvertX, stick.Right.InvertY, stick.Swap)
	t.Logf("triggers raw=%x left={c=%d r=%d curve=%x} right={c=%d r=%d curve=%x} swap=%v",
		trigger.Raw, trigger.Left.Center, trigger.Left.Range, trigger.Left.Curve,
		trigger.Right.Center, trigger.Right.Range, trigger.Right.Curve, trigger.Swap)
}

func testAnalogSettings(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	stick, err := dev.ReadStickSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	trigger, err := dev.ReadTriggerSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	describeSettings(t, stick, trigger)
	if !writes {
		t.Log("write disabled by GOLINKER_ALLOW_WRITES")
		return
	}
	if err := dev.WriteStickSettings(ctx, *stick); err != nil {
		t.Fatal(err)
	}
	if err := dev.WriteTriggerSettings(ctx, *trigger); err != nil {
		t.Fatal(err)
	}
	stickBack, _ := dev.ReadStickSettings(ctx)
	triggerBack, _ := dev.ReadTriggerSettings(ctx)
	if stickBack == nil || triggerBack == nil || !bytes.Equal(stick.Raw[:], stickBack.Raw[:]) || !bytes.Equal(trigger.Raw[:], triggerBack.Raw[:]) {
		t.Fatal("analog settings did not round-trip")
	}
}

func testMappings(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	m, err := dev.ReadButtonMappings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("mappings=%d", len(m.Pairs))
	for i, p := range m.Pairs {
		t.Logf("%2d: 0x%02x -> 0x%02x", i+1, uint16(p.Input), uint16(p.Output))
	}
	if !writes {
		t.Log("write disabled")
		return
	}
	if err := dev.WriteButtonMappings(ctx, *m); err != nil {
		t.Fatal(err)
	}
}

func testTurbo(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	turbo, err := dev.ReadTurboSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("turbo speed=%d global=%02x,%02x supported=%d raw=%x", turbo.Speed, uint16(turbo.GlobalKeys[0]), uint16(turbo.GlobalKeys[1]), len(turbo.Supported), turbo.Raw)
	if !writes {
		t.Log("write disabled")
		return
	}
	if err := dev.WriteTurboSettings(ctx, *turbo); err != nil {
		t.Fatal(err)
	}
}

func testOther(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	m, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m.ShutdownInfinite() {
		t.Log("inactivity shutdown=infinite")
	} else {
		t.Logf("inactivity shutdown=%s", m.ShutdownAfter())
	}
	if !writes {
		return
	}
	backup := m
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = dev.WriteMotorConfig(rctx, backup)
	}()
	if m.ShutdownInfinite() {
		_ = m.SetShutdownAfter(10 * time.Minute)
	} else {
		_ = m.SetShutdownAfter(m.ShutdownAfter() + time.Minute)
	}
	if err := dev.WriteMotorConfig(ctx, m); err != nil {
		t.Fatal(err)
	}
}

func parseHIDSensorReport(r hidpro.Report) (SensorFrame, bool) {
	if len(r.Data) < 25 || r.Data[0] != 0x30 {
		return SensorFrame{}, false
	}
	var s SensorFrame
	s.Time = r.Time
	for i := 0; i < 3; i++ {
		s.Accel[i] = int16(uint16(r.Data[13+i*2]) | uint16(r.Data[14+i*2])<<8)
		s.Gyro[i] = int16(uint16(r.Data[19+i*2]) | uint16(r.Data[20+i*2])<<8)
	}
	return s, true
}

func testSensor(t *testing.T, ctx context.Context, dev *Device, hid *hidpro.Device) {
	if hid == nil {
		t.Log("HID IMU service not present")
	} else {
		var samples []SensorFrame
		deadline := time.After(3 * time.Second)
	loop:
		for {
			select {
			case <-deadline:
				break loop
			case r, ok := <-hid.Reports():
				if !ok {
					break loop
				}
				if s, ok := parseHIDSensorReport(r); ok {
					samples = append(samples, s)
				}
			}
		}
		if len(samples) >= 10 {
			cal, err := CalibrateGyro(samples, 4096)
			if err == nil {
				t.Logf("HID samples=%d bias=(%.1f,%.1f,%.1f) sd=(%.2f,%.2f,%.2f)", cal.Samples, cal.Bias[0], cal.Bias[1], cal.Bias[2], cal.StdDev[0], cal.StdDev[1], cal.StdDev[2])
			}
		} else {
			t.Logf("HID IMU samples=%d", len(samples))
		}
	}
	sctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := dev.StartSensor(sctx); err != nil {
		t.Logf("BLE sensor start: %v", err)
		return
	}
	count := 0
	deadline := time.After(3 * time.Second)
	for {
		select {
		case <-deadline:
			t.Logf("BLE 0x5C samples=%d", count)
			return
		case <-dev.Sensor():
			count++
		}
	}
}

func testSticks(t *testing.T, hid *hidpro.Device, xpad *xinput.Device) {
	duration := hardwareInputDuration()
	t.Logf("move both sticks through their full range for %s", duration)
	var minX, maxX, minY, maxY float64
	moved := false
	if xpad != nil {
		minX, maxX, minY, maxY = 1, -1, 1, -1
		deadline := time.Now().Add(duration)
		for time.Now().Before(deadline) {
			s, err := xpad.State()
			if err != nil {
				break
			}
			for _, pair := range [][2]float64{{s.LeftX, s.LeftY}, {s.RightX, s.RightY}} {
				minX = mathMin(minX, pair[0])
				maxX = mathMax(maxX, pair[0])
				minY = mathMin(minY, pair[1])
				maxY = mathMax(maxY, pair[1])
			}
			time.Sleep(20 * time.Millisecond)
		}
	} else if hid != nil {
		minX, maxX, minY, maxY = 1, -1, 1, -1
		for _, s := range collectHIDStates(hid, duration) {
			for _, pair := range [][2]int16{{s.sticks[0], s.sticks[1]}, {s.sticks[2], s.sticks[3]}} {
				x := (float64(pair[0]) - 2048) / 2048
				y := (float64(pair[1]) - 2048) / 2048
				minX, maxX = mathMin(minX, x), mathMax(maxX, x)
				minY, maxY = mathMin(minY, y), mathMax(maxY, y)
			}
		}
	} else {
		t.Skip("no stick input service visible")
	}
	moved = maxX-minX > 0.5 || maxY-minY > 0.5
	t.Logf("stick range X=[%.2f,%.2f] Y=[%.2f,%.2f] moved=%v", minX, maxX, minY, maxY, moved)
	if requireMotion() && !moved {
		t.Fatal("no significant stick movement observed")
	}
}

func testTriggers(t *testing.T, xpad *xinput.Device) {
	if xpad == nil {
		t.Skip("analog trigger service not visible; HID gamepad exposes digital trigger buttons only")
	}
	duration := hardwareInputDuration()
	t.Logf("press both triggers through their full range for %s", duration)
	maxL, maxR := 0.0, 0.0
	deadline := time.Now().Add(duration)
	for time.Now().Before(deadline) {
		s, err := xpad.State()
		if err != nil {
			break
		}
		maxL = mathMax(maxL, s.LeftTrigger)
		maxR = mathMax(maxR, s.RightTrigger)
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("trigger max LT=%.2f RT=%.2f", maxL, maxR)
	if requireMotion() && (maxL < 0.5 || maxR < 0.5) {
		t.Fatal("analog trigger movement not observed")
	}
}

func testGyroMotion(t *testing.T, hid *hidpro.Device) {
	if hid == nil {
		t.Skip("HID IMU service not visible")
	}
	duration := hardwareInputDuration()
	t.Logf("rotate the controller around each axis for %s", duration)
	var maxGyro [3]float64
	deadline := time.Now().Add(duration)
	for time.Now().Before(deadline) {
		select {
		case r, ok := <-hid.Reports():
			if !ok {
				return
			}
			s, ok := parseHIDSensorReport(r)
			if !ok {
				continue
			}
			for i := 0; i < 3; i++ {
				v := mathAbs(float64(s.Gyro[i]))
				if v > maxGyro[i] {
					maxGyro[i] = v
				}
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Logf("gyro max X=%.0f Y=%.0f Z=%.0f", maxGyro[0], maxGyro[1], maxGyro[2])
	if requireMotion() && maxGyro[0] < 300 && maxGyro[1] < 300 && maxGyro[2] < 300 {
		t.Fatal("no significant gyro movement observed")
	}
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func mathMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func mathMax(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func testButtons(t *testing.T, hid *hidpro.Device) {
	if hid == nil {
		t.Skip("HID service not present")
	}
	states := collectHIDStates(hid, 15*time.Second)
	last := ""
	for _, s := range states {
		b := strings.Join(s.buttons, ",")
		if b != last {
			t.Logf("%s buttons=%s", s.time.Format("15:04:05.000"), b)
			last = b
		}
	}
}

type hidState struct {
	time    time.Time
	buttons []string
	sticks  [4]int16
}

func collectHIDStates(hid *hidpro.Device, duration time.Duration) []hidState {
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
			if len(r.Data) < 6 || (r.Data[0] != 0x30 && r.Data[0] != 0x3f) {
				continue
			}
			s := hidState{time: r.Time}
			if len(r.Data) >= 12 {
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
			add(1<<16, "DPAD_DOWN")
			add(1<<17, "DPAD_RIGHT")
			add(1<<18, "DPAD_LEFT")
			add(1<<19, "DPAD_UP")
			out = append(out, s)
		}
	}
}

func readLightsRetry(t *testing.T, ctx context.Context, dev *Device) []Light {
	t.Helper()
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		lights, err := dev.ReadLights(ctx)
		if err == nil {
			return lights
		}
		last = err
		t.Logf("lighting read attempt %d failed: %v", attempt, err)
		time.Sleep(700 * time.Millisecond)
	}
	t.Fatalf("read lighting: %v", last)
	return nil
}

func testLights(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	backup := readLightsRetry(t, ctx, dev)
	for _, l := range backup {
		t.Logf("zone=%d rgb=(%d,%d,%d) brightness=%d speed=%d breath=%v", l.Zone, l.R, l.G, l.B, l.Brightness, l.Speed, l.Breathing)
	}
	if !writes || len(backup) == 0 {
		return
	}
	test := append([]Light(nil), backup...)
	test[0].R, test[0].G, test[0].B = 255, 0, 0
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = dev.WriteLights(rctx, backup)
	}()
	if err := dev.WriteLights(ctx, test); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
}

func testLights4(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	backup := readLightsRetry(t, ctx, dev)
	if !writes {
		return
	}
	zones := []Light{
		{Zone: 1, R: 255, G: 0, B: 0, Brightness: 255, Data5: 0x80},
		{Zone: 2, R: 0, G: 255, B: 0, Brightness: 255, Data5: 0x80},
		{Zone: 3, R: 0, G: 0, B: 255, Brightness: 255, Data5: 0x80},
		{Zone: 4, R: 255, G: 255, B: 255, Brightness: 255, Data5: 0x80},
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = dev.WriteLights(rctx, backup)
	}()
	if err := dev.WriteLights(ctx, zones); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
}

func testLightFX(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	backup := readLightsRetry(t, ctx, dev)
	if !writes || len(backup) == 0 {
		return
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = dev.WriteLights(rctx, backup)
	}()
	for _, speed := range []int{0, 128, 2047} {
		l := backup[0]
		l.R, l.G, l.B = 255, 0, 0
		l.SetBreathing(true)
		l.SetSpeed(speed)
		if err := dev.WriteLights(ctx, []Light{l}); err != nil {
			t.Fatal(err)
		}
		t.Logf("red breathing speed=%d", speed)
		time.Sleep(2 * time.Second)
	}
}

func testMotors(t *testing.T, ctx context.Context, dev *Device, writes bool) {
	backup, err := dev.ReadMotorConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("motors L=%d R=%d LQ=%d RQ=%d shutdown=%s", backup.Left, backup.Right, backup.LeftShock, backup.RightShock, backup.ShutdownAfter())
	if !writes {
		return
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = dev.WriteMotorConfig(rctx, backup)
	}()
	for _, level := range []int{200, 150, 100, 50, 0} {
		m := backup
		m.Left, m.Right, m.LeftShock, m.RightShock = level, level, level, level
		if err := dev.WriteMotorConfig(ctx, m); err != nil {
			t.Fatal(err)
		}
		t.Logf("motors all=%d", level)
		if dev.HasRumble() {
			_ = dev.Rumble(ctx, 1, 1, 900*time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func testMacros(t *testing.T, ctx context.Context, dev *Device, hid *hidpro.Device, caps *Capabilities, writes bool) {
	layout, err := dev.ReadMacroLayout(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("macro layout=%v", layout)
	slot := 0
	if caps == nil || slot >= len(caps.Macros) || !caps.Macros[slot] {
		t.Skip("macro slot 0 not advertised")
	}
	backup, err := dev.ReadMacroRaw(ctx, slot)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("macro backup=%x", backup)
	if !writes {
		return
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = dev.WriteMacroRaw(rctx, slot, trimTestMacroRecord(backup))
	}()
	m := Macro{Slot: slot, Loop: 500 * time.Millisecond, Steps: []MacroStep{
		{Duration: 400 * time.Millisecond, Buttons: []KeyCode{KeyA}},
		{Duration: 400 * time.Millisecond},
		{Duration: 400 * time.Millisecond, Buttons: []KeyCode{KeyB}},
		{Duration: 400 * time.Millisecond},
		{Duration: 100 * time.Millisecond},
	}}
	if err := dev.WriteMacro(ctx, m, layout); err != nil {
		t.Fatal(err)
	}
	raw, err := dev.ReadMacroRaw(ctx, slot)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("macro readback=%x", raw)
	if hid != nil {
		t.Log("hold the macro trigger now; collecting HID for 5s")
		states := collectHIDStates(hid, 5*time.Second)
		var seenA, seenB bool
		for _, s := range states {
			for _, b := range s.buttons {
				if b == "A" {
					seenA = true
				}
				if b == "B" {
					seenB = true
				}
			}
		}
		t.Logf("macro HID observed A=%v B=%v", seenA, seenB)
	}
}

func trimTestMacroRecord(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte{2, 0, 0}
	}
	total := int(raw[0])
	if total >= 2 && 3+total <= len(raw) {
		return append([]byte(nil), raw[:3+total]...)
	}
	return raw
}
