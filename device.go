// Package golinker implements the KeyLinker configuration protocol.
//
// The package never scans, connects or owns a BLE/HID device. The application
// connects and subscribes to the vendor GATT notifications, then hands the raw
// encrypted frames to a Transport. New starts the protocol session; Open also
// performs the handshake and reads identity/capabilities.
package golinker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/operaodev/golinker/internal/protocol"
)

const (
	// ServiceUUID is the primary KeyLinker configuration service.
	ServiceUUID = "d7f010e0-660d-46e9-96c3-19c4148bdab5"
	// WriteCharUUID receives encrypted commands.
	WriteCharUUID = "d7f010e1-660d-46e9-96c3-19c4148bdab5"
	// NotifyCharUUID delivers encrypted responses and live reports.
	NotifyCharUUID = "d7f010e2-660d-46e9-96c3-19c4148bdab5"

	opHandshake = 0x16
	opWrapper   = 0x19
	opInfo      = 0x91
	opFeatures  = 0xb0
)

var (
	// ErrClosed is returned after Close.
	ErrClosed = errors.New("golinker: device closed")
	// ErrUnsupported means the controller/transport cannot perform the request.
	ErrUnsupported = errors.New("golinker: unsupported by this device or transport")
)

// Transport is one already-connected, notification-subscribed frame channel.
// Write receives encrypted bytes exactly as they must be written to the vendor
// characteristic. Notifications must yield the encrypted characteristic value
// without any framing modifications.
type Transport interface {
	Write(ctx context.Context, frame []byte) error
	Notifications() <-chan []byte
}

// Option configures a Device.
type Option func(*Device)

// WithTimeout changes the response timeout (default 5 seconds).
func WithTimeout(d time.Duration) Option {
	return func(dv *Device) {
		if d > 0 {
			dv.timeout = d
		}
	}
}

// WithDebug installs a trace callback. It may be called concurrently.
func WithDebug(fn func(format string, args ...any)) Option {
	return func(dv *Device) { dv.debug = fn }
}

// WithActivator adds optional host-side motor activation (for example HID).
func WithActivator(a MotorActivation) Option {
	return func(dv *Device) { dv.activator = a }
}

type waiter struct {
	opcode byte
	ch     chan protocol.Frame
}

// Device is a live KeyLinker protocol session over an application-owned
// transport.
type Device struct {
	transport Transport
	session   *protocol.Session
	timeout   time.Duration
	debug     func(string, ...any)
	activator MotorActivation

	writeMu   sync.Mutex
	requestMu sync.Mutex
	pendingMu sync.Mutex
	pending   map[byte]*waiter

	closeOnce sync.Once
	done      chan struct{}
	closed    chan struct{}

	sensorCh chan SensorFrame
	inputCh  chan InputEvent
}

// New starts a protocol session. It performs no I/O.
func New(t Transport, opts ...Option) (*Device, error) {
	if t == nil {
		return nil, errors.New("golinker: nil transport")
	}
	d := &Device{
		transport: t,
		session:   protocol.NewSession(),
		timeout:   5 * time.Second,
		pending:   make(map[byte]*waiter),
		done:      make(chan struct{}),
		closed:    make(chan struct{}),
		sensorCh:  make(chan SensorFrame, 64),
		inputCh:   make(chan InputEvent, 64),
	}
	for _, opt := range opts {
		opt(d)
	}
	go d.readLoop()
	return d, nil
}

// Open creates a session and performs the KeyLinker handshake.
func Open(ctx context.Context, t Transport, opts ...Option) (*Device, error) {
	d, err := New(t, opts...)
	if err != nil {
		return nil, err
	}
	if err := d.Handshake(ctx); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

func (d *Device) logf(format string, args ...any) {
	if d.debug != nil {
		d.debug(format, args...)
	}
}

// Handshake sends the verified 0x16(03 DF A9 01) initialization frame.
func (d *Device) Handshake(ctx context.Context) error {
	_, err := d.requestSimple(ctx, opHandshake, []byte{0x03, 0xdf, 0xa9, 0x01}, false)
	return err
}

// Send performs a one-way write, without waiting for a response.
func (d *Device) Send(ctx context.Context, opcode byte, payload []byte) error {
	plain := d.session.BuildSimple(opcode, payload)
	return d.writePlain(ctx, plain)
}

// Close stops the session. It never closes the application's transport.
func (d *Device) Close() error {
	d.closeOnce.Do(func() {
		close(d.done)
		d.pendingMu.Lock()
		for seq, w := range d.pending {
			delete(d.pending, seq)
			close(w.ch)
		}
		d.pendingMu.Unlock()
	})
	return nil
}

// Closed is closed when the notification source ends or Close is called.
func (d *Device) Closed() <-chan struct{} { return d.closed }

func (d *Device) readLoop() {
	defer close(d.closed)
	src := d.transport.Notifications()
	for {
		select {
		case <-d.done:
			return
		case raw, ok := <-src:
			if !ok {
				return
			}
			if len(raw) < 5 {
				d.logf("RX invalid length=%d", len(raw))
				continue
			}
			f, err := protocol.Decode(raw)
			if err != nil {
				d.logf("RX decode: %v", err)
				continue
			}
			if !f.SumOK {
				d.logf("RX bad checksum op=0x%02x seq=0x%02x", f.Opcode, f.Seq)
				continue
			}
			d.dispatchFrame(f)
		}
	}
}

func (d *Device) dispatchFrame(f protocol.Frame) {
	if f.Opcode == 0x1f {
		d.handleInputFrame(f)
	}

	opcode := f.Opcode
	if f.Opcode == opWrapper {
		d.pendingMu.Lock()
		w := d.pending[f.Seq]
		d.pendingMu.Unlock()
		if w != nil {
			opcode = w.opcode
		}
	}

	d.pendingMu.Lock()
	matchSeq := f.Seq
	w := d.pending[matchSeq]
	if w == nil && f.Opcode != opWrapper {
		// Some firmware echo a different sequence but keep the opcode.
		for seq, c := range d.pending {
			if c.opcode == opcode {
				w, matchSeq = c, seq
				break
			}
		}
	}
	if w != nil {
		delete(d.pending, matchSeq)
	}
	d.pendingMu.Unlock()

	if w == nil {
		d.logf("RX unsolicited op=0x%02x seq=0x%02x payload=%x", opcode, f.Seq, f.Payload)
		return
	}
	out := f
	out.Opcode = opcode
	d.logf("RX op=0x%02x seq=0x%02x payload=%x", out.Opcode, out.Seq, out.Payload)
	w.ch <- out
}

func (d *Device) writePlain(ctx context.Context, plain []byte) error {
	select {
	case <-d.closed:
		return ErrClosed
	default:
	}
	wire := protocol.Encrypt(plain)
	d.logf("TX %x", wire)
	d.writeMu.Lock()
	err := d.transport.Write(ctx, wire)
	d.writeMu.Unlock()
	if err != nil {
		return fmt.Errorf("golinker: write: %w", err)
	}
	return nil
}

// requestSimple writes and optionally waits for a response.
func (d *Device) requestSimple(ctx context.Context, opcode byte, payload []byte, wait bool) (protocol.Frame, error) {
	if !wait {
		return protocol.Frame{}, d.Send(ctx, opcode, payload)
	}
	plain := d.session.BuildSimple(opcode, payload)
	return d.exchange(ctx, plain, opcode, plain[2])
}

// requestPacked writes a packed frame using the app's cycling length tag.
func (d *Device) requestPacked(ctx context.Context, opcode byte, payload []byte, seqTag uint8, wait bool) (protocol.Frame, error) {
	plain := d.session.BuildPackedAuto(opcode, payload, seqTag)
	if !wait {
		return protocol.Frame{}, d.writePlain(ctx, plain)
	}
	return d.exchange(ctx, plain, opcode, plain[2])
}

// requestPackedTag writes a packed frame with an explicit length tag. Macro
// writes use the macro slot as this tag (util/e.java m0()).
func (d *Device) requestPackedTag(ctx context.Context, opcode byte, payload []byte, lengthTag, seqTag uint8, wait bool) (protocol.Frame, error) {
	plain := d.session.BuildPacked(opcode, payload, lengthTag, seqTag)
	if !wait {
		return protocol.Frame{}, d.writePlain(ctx, plain)
	}
	return d.exchange(ctx, plain, opcode, plain[2])
}

func (d *Device) requestBlock(ctx context.Context, opcode byte, payload []byte, block int, wait bool) (protocol.Frame, error) {
	plain := d.session.BuildBlock(opcode, payload, block)
	if !wait {
		return protocol.Frame{}, d.writePlain(ctx, plain)
	}
	return d.exchange(ctx, plain, opcode, plain[2])
}

func (d *Device) exchange(ctx context.Context, plain []byte, opcode, seq byte) (protocol.Frame, error) {
	select {
	case <-d.closed:
		return protocol.Frame{}, ErrClosed
	default:
	}
	d.requestMu.Lock()
	defer d.requestMu.Unlock()

	w := &waiter{opcode: opcode, ch: make(chan protocol.Frame, 1)}
	d.pendingMu.Lock()
	d.pending[seq] = w
	d.pendingMu.Unlock()
	defer func() {
		d.pendingMu.Lock()
		delete(d.pending, seq)
		d.pendingMu.Unlock()
	}()

	// Serialize request/response exchanges. The controller has a very small
	// command queue and overlapping requests can lose replies.
	d.writeMu.Lock()
	err := d.writeLocked(ctx, plain)
	d.writeMu.Unlock()
	if err != nil {
		return protocol.Frame{}, err
	}

	timer := time.NewTimer(d.timeout)
	defer timer.Stop()
	select {
	case f, ok := <-w.ch:
		if !ok {
			return protocol.Frame{}, ErrClosed
		}
		return f, nil
	case <-ctx.Done():
		return protocol.Frame{}, ctx.Err()
	case <-timer.C:
		return protocol.Frame{}, fmt.Errorf("golinker: timeout waiting for opcode 0x%02x seq=0x%02x", opcode, seq)
	case <-d.done:
		return protocol.Frame{}, ErrClosed
	}
}

func (d *Device) writeLocked(ctx context.Context, plain []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	wire := protocol.Encrypt(plain)
	d.logf("TX %x", wire)
	if err := d.transport.Write(ctx, wire); err != nil {
		return fmt.Errorf("golinker: write: %w", err)
	}
	return nil
}

// Info reads identity/firmware (code 145).
func (d *Device) Info(ctx context.Context) (*DeviceInfo, error) {
	f, err := d.requestSimple(ctx, opInfo, nil, true)
	if err != nil {
		return nil, err
	}
	return ParseDeviceInfo(f.Payload)
}

// Capabilities reads the feature bitfields with 0xB0(0,1).
func (d *Device) Capabilities(ctx context.Context) (*Capabilities, error) {
	f, err := d.requestSimple(ctx, opFeatures, []byte{0, 1}, true)
	if err != nil {
		return nil, err
	}
	return ParseCapabilities(f.Payload)
}

// RawRequest is an advanced escape hatch for diagnostics. The caller owns the
// interpretation of the response.
func (d *Device) RawRequest(ctx context.Context, opcode byte, payload []byte) ([]byte, error) {
	f, err := d.requestSimple(ctx, opcode, payload, true)
	if err != nil {
		return nil, err
	}
	return f.Payload, nil
}

// Rumble activates the motors through the optional MotorActivation. Values
// are 0..1. This is separate from SetMotorConfig, which stores intensity
// settings on the controller.
func (d *Device) Rumble(ctx context.Context, left, right float64, duration time.Duration) error {
	if d.activator == nil {
		return ErrUnsupported
	}
	if left < 0 {
		left = 0
	} else if left > 1 {
		left = 1
	}
	if right < 0 {
		right = 0
	} else if right > 1 {
		right = 1
	}
	return d.activator.Rumble(ctx, left, right, duration)
}

// HasRumble reports whether motor activation is available.
func (d *Device) HasRumble() bool { return d.activator != nil }
