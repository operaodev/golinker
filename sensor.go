package golinker

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/operaodev/golinker/internal/protocol"
)

const (
	opTestStream = 0x1b
	opPoll       = 0x1d
)

// SensorFrame is one raw IMU sample. Values are signed 16-bit firmware units.
type SensorFrame struct {
	Time  time.Time `json:"time"`
	Accel [3]int16  `json:"accel"`
	Gyro  [3]int16  `json:"gyro"`
	Raw   []byte    `json:"-"`
}

// InputEvent is a non-IMU 0x1F test-stream notification. The event wire format
// varies by firmware; Raw is always preserved.
type InputEvent struct {
	Time    time.Time `json:"time"`
	Payload []byte    `json:"payload"`
}

// ParseSensorPayload decodes the BLE 0x1F/0x5C report payload.
func ParseSensorPayload(payload []byte) (SensorFrame, error) {
	// payload: [0e] [00] [5c] [ax..gz]
	if len(payload) < 15 || payload[2] != 0x5c {
		return SensorFrame{}, fmt.Errorf("golinker: not a 0x5C sensor payload")
	}
	var f SensorFrame
	f.Time = time.Now()
	f.Raw = append([]byte(nil), payload...)
	for i := 0; i < 3; i++ {
		f.Accel[i] = int16(binary.LittleEndian.Uint16(payload[3+i*2 : 5+i*2]))
		f.Gyro[i] = int16(binary.LittleEndian.Uint16(payload[9+i*2 : 11+i*2]))
	}
	return f, nil
}

func (d *Device) handleInputFrame(f protocol.Frame) {
	if len(f.Payload) >= 3 && f.Payload[2] == 0x5c {
		s, err := ParseSensorPayload(f.Payload)
		if err == nil {
			select {
			case d.sensorCh <- s:
			default:
			}
		}
		return
	}
	e := InputEvent{Time: time.Now(), Payload: append([]byte(nil), f.Payload...)}
	select {
	case d.inputCh <- e:
	default:
	}
}

// Sensor returns the live BLE IMU stream. Call StartSensor to begin it.
func (d *Device) Sensor() <-chan SensorFrame { return d.sensorCh }

// InputEvents returns non-IMU live test events when the firmware emits them.
func (d *Device) InputEvents() <-chan InputEvent { return d.inputCh }

// EnterSensorCalibration sends the same 0x1D [03 DF AB 10] command used by the
// KeyLinker "Sensor Calibration" button. This enters the controller's guided
// calibration mode; the physical confirmation on the gamepad still has to be
// performed by the user. It does not modify configuration by itself.
func (d *Device) EnterSensorCalibration(ctx context.Context) error {
	return d.Send(ctx, opPoll, []byte{0x03, 0xdf, 0xab, 0x10})
}

// StartSensor starts the BLE test stream and polls it every 750 ms. The stream
// stops when ctx ends or the Device closes. If this firmware does not emit
// 0x5C on the BLE channel, inspect visible HID services for report 0x30.
func (d *Device) StartSensor(ctx context.Context) error {
	if err := d.Send(ctx, opTestStream, []byte{0x02, 0xdf, 0xab}); err != nil {
		return err
	}
	go func() {
		ticker := time.NewTicker(750 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.done:
				return
			case <-ticker.C:
				pollCtx, cancel := context.WithTimeout(context.Background(), d.timeout)
				_ = d.Send(pollCtx, opPoll, []byte{0x05, 0xdf, 0xab, 0x00, 0x0a, 0x00})
				cancel()
			}
		}
	}()
	return nil
}

// GyroCalibration is a host-side zero-bias estimate. It does not modify
// persistent firmware calibration.
type GyroCalibration struct {
	Bias      [3]float64 `json:"bias"`
	StdDev    [3]float64 `json:"std_dev"`
	AccelMean [3]float64 `json:"accel_mean"`
	AccelG    float64    `json:"accel_g"`
	Samples   int        `json:"samples"`
}

// CalibrateGyro computes the gyro zero-bias from stationary samples.
func CalibrateGyro(samples []SensorFrame, accelScale float64) (GyroCalibration, error) {
	if len(samples) < 10 {
		return GyroCalibration{}, fmt.Errorf("golinker: need at least 10 samples, got %d", len(samples))
	}
	if accelScale <= 0 {
		accelScale = 4096
	}
	var g [3]float64
	var a [3]float64
	for _, s := range samples {
		for i := 0; i < 3; i++ {
			g[i] += float64(s.Gyro[i])
			a[i] += float64(s.Accel[i])
		}
	}
	n := float64(len(samples))
	for i := 0; i < 3; i++ {
		g[i] /= n
		a[i] /= n
	}
	var variance [3]float64
	for _, s := range samples {
		for i := 0; i < 3; i++ {
			d := float64(s.Gyro[i]) - g[i]
			variance[i] += d * d
		}
	}
	for i := 0; i < 3; i++ {
		variance[i] /= n
	}
	c := GyroCalibration{Bias: g, AccelMean: a, Samples: len(samples), AccelG: math.Sqrt(a[0]*a[0]+a[1]*a[1]+a[2]*a[2]) / accelScale}
	for i := 0; i < 3; i++ {
		c.StdDev[i] = math.Sqrt(variance[i])
	}
	return c, nil
}

// Apply removes the calibrated bias from one frame.
func (c GyroCalibration) Apply(s SensorFrame) SensorFrame {
	out := s
	for i := 0; i < 3; i++ {
		v := float64(s.Gyro[i]) - c.Bias[i]
		if v < math.MinInt16 {
			v = math.MinInt16
		} else if v > math.MaxInt16 {
			v = math.MaxInt16
		}
		out.Gyro[i] = int16(math.Round(v))
	}
	return out
}
