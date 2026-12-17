package golinker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	opHandshake = 0x16
	opWrapper   = 0x19
)

// ErrClosed is returned after Close or when the notifications channel ends.
var ErrClosed = errors.New("golinker: device closed")

// Transport is one already-connected, notification-subscribed frame channel.
type Transport interface {
	Write(ctx context.Context, frame []byte) error
	Notifications() <-chan []byte
	// ServiceUUIDs returns the GATT service UUIDs advertised by the controller.
	ServiceUUIDs() []string
}

// Option configures a Device.
type Option func(*Device)

// WithTimeout changes the response timeout (default 5 seconds).
func WithTimeout(d time.Duration) Option {
	return func(dev *Device) {
		if d > 0 {
			dev.timeout = d
		}
	}
}

type command struct {
	ctx  context.Context
	run  func() error
	done chan error
}

type waiter struct {
	opcode byte
	ch     chan Frame
}

// Device serializes all operations through one worker. State fields are only
// touched from inside worker closures.
type Device struct {
	transport Transport
	session   *Session
	timeout   time.Duration

	queue    chan command
	closed   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	pendingMu sync.Mutex
	pending   map[byte]*waiter

	mapping        ButtonMapping
	turbo          TurboMapping
	turboRaw       [turboRawLen]byte
	turboSupported []Button
	turboAuto      []Button
	lightingCount  int
	lighting       LightingZones
	motorSlots     []int
	motorRaw       [motorRawLen]byte
	vibration      Vibration
	triggers       Triggers
	triggerRaw     [triggerRawLen]byte
	joysticks      Joysticks
	joystickRaw    [joystickRawLen]byte
	macroLayout    []Button
	macroSlots     []int
	macros         Macros
	macroRaw       map[int][]byte

	firmwareDone   chan struct{}
	firmware       *FirmwareStatus
	firmwareErr    error
	cancelFirmware context.CancelFunc

	info         *DeviceInfo
	capabilities *Capabilities
}

// Open connects the protocol session, performs the handshake and loads the
// current button mapping before returning. It first checks that the transport
// advertises a compatible configuration service.
func Open(ctx context.Context, t Transport, opts ...Option) (*Device, error) {
	if t == nil {
		return nil, errors.New("golinker: nil transport")
	}
	if !IsCompatible(t.ServiceUUIDs()) {
		return nil, ErrIncompatible
	}
	d := &Device{
		transport: t,
		session:   NewSession(),
		timeout:   5 * time.Second,
		queue:     make(chan command, 64),
		closed:    make(chan struct{}),
		pending:   make(map[byte]*waiter),
	}
	for _, opt := range opts {
		opt(d)
	}
	d.wg.Add(2)
	go d.worker()
	go d.readLoop()

	if err := d.submit(ctx, func() error {
		_, err := d.requestSimple(ctx, opHandshake, []byte{0x03, 0xdf, 0xa9, 0x01}, false)
		return err
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: handshake: %w", err)
	}

	if err := d.submit(ctx, func() error {
		info, err := d.readInfo(ctx)
		if err != nil {
			return fmt.Errorf("info: %w", err)
		}
		caps, err := d.readCapabilities(ctx)
		if err != nil {
			return fmt.Errorf("capabilities: %w", err)
		}
		d.info = info
		d.capabilities = caps
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read device info: %w", err)
	}

	if err := d.submit(ctx, func() error {
		m, err := d.readButtonMapping(ctx)
		if err != nil {
			return err
		}
		d.mapping = m
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read button mapping: %w", err)
	}

	if err := d.submit(ctx, func() error {
		tm, raw, supported, auto, err := d.readTurboMapping(ctx)
		if err != nil {
			return err
		}
		d.turbo = tm
		d.turboRaw = raw
		d.turboSupported = supported
		d.turboAuto = auto
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read turbo mapping: %w", err)
	}

	if err := d.submit(ctx, func() error {
		count := d.capabilities.LightZones
		d.lightingCount = count
		if count == 0 {
			d.lighting = LightingZones{}
			return nil
		}
		z, err := d.readLighting(ctx, count)
		if err != nil {
			return err
		}
		d.lighting = z
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read lighting: %w", err)
	}

	if err := d.submit(ctx, func() error {
		slots := motorSlotsFromCapabilities(d.capabilities)
		d.motorSlots = slots
		if len(slots) == 0 {
			d.vibration = Vibration{}
			d.motorRaw = [motorRawLen]byte{}
			return nil
		}
		v, raw, err := d.readVibration(ctx, slots)
		if err != nil {
			return err
		}
		d.vibration = v
		d.motorRaw = raw
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read vibration: %w", err)
	}

	if err := d.submit(ctx, func() error {
		tr, raw, err := d.readTriggers(ctx)
		if err != nil {
			return err
		}
		d.triggers = tr
		d.triggerRaw = raw
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read triggers: %w", err)
	}

	if err := d.submit(ctx, func() error {
		j, raw, err := d.readJoysticks(ctx)
		if err != nil {
			return err
		}
		d.joysticks = j
		d.joystickRaw = raw
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read joysticks: %w", err)
	}

	if err := d.submit(ctx, func() error {
		layout, slots, macros, raws, err := d.readMacros(ctx, d.capabilities)
		if err != nil {
			return err
		}
		d.macroLayout = layout
		d.macroSlots = slots
		d.macros = macros
		d.macroRaw = raws
		return nil
	}); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("golinker: read macros: %w", err)
	}

	d.startFirmwareFetch()
	return d, nil
}

func (d *Device) worker() {
	defer d.wg.Done()
	for {
		select {
		case <-d.closed:
			return
		case cmd := <-d.queue:
			select {
			case <-d.closed:
				cmd.done <- ErrClosed
				continue
			default:
			}
			if err := cmd.ctx.Err(); err != nil {
				cmd.done <- err
				continue
			}
			cmd.done <- runCommand(cmd.run)
		}
	}
}

func runCommand(run func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("golinker: panic: %v", r)
		}
	}()
	return run()
}

func (d *Device) submit(ctx context.Context, run func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-d.closed:
		return ErrClosed
	default:
	}

	cmd := command{
		ctx:  ctx,
		run:  run,
		done: make(chan error, 1),
	}
	select {
	case d.queue <- cmd:
	case <-ctx.Done():
		return ctx.Err()
	case <-d.closed:
		return ErrClosed
	}

	select {
	case err := <-cmd.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-d.closed:
		return ErrClosed
	}
}

func (d *Device) stop() {
	d.stopOnce.Do(func() {
		close(d.closed)
		d.pendingMu.Lock()
		for seq, w := range d.pending {
			delete(d.pending, seq)
			close(w.ch)
		}
		d.pendingMu.Unlock()
	})
}

// Close stops the worker and notification loop. It never closes the caller's
// transport.
func (d *Device) Close() error {
	if d.cancelFirmware != nil {
		d.cancelFirmware()
	}
	d.stop()
	d.wg.Wait()
	return nil
}

func (d *Device) readLoop() {
	defer d.wg.Done()
	defer d.stop()
	src := d.transport.Notifications()
	for {
		select {
		case <-d.closed:
			return
		case raw, ok := <-src:
			if !ok {
				return
			}
			if len(raw) < 5 {
				continue
			}
			f, err := Decode(raw)
			if err != nil || !f.SumOK {
				continue
			}
			d.dispatchFrame(f)
		}
	}
}

func (d *Device) dispatchFrame(f Frame) {
	opcode := f.Opcode
	d.pendingMu.Lock()
	if f.Opcode == opWrapper {
		if w := d.pending[f.Seq]; w != nil {
			opcode = w.opcode
		}
	}
	matchSeq := f.Seq
	w := d.pending[matchSeq]
	if w == nil && f.Opcode != opWrapper {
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
		return
	}
	out := f
	out.Opcode = opcode
	w.ch <- out
}

// writePlain sends one frame without waiting for a response. Must run from the
// worker (or during Open before the worker is used).
func (d *Device) writePlain(ctx context.Context, plain []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.transport.Write(ctx, Encrypt(plain)); err != nil {
		return fmt.Errorf("golinker: write: %w", err)
	}
	return nil
}

func (d *Device) requestSimple(ctx context.Context, opcode byte, payload []byte, wait bool) (Frame, error) {
	plain := d.session.BuildSimple(opcode, payload)
	if !wait {
		return Frame{}, d.writePlain(ctx, plain)
	}
	return d.exchange(ctx, plain, opcode, plain[2])
}

func (d *Device) requestPacked(ctx context.Context, opcode byte, payload []byte, seqTag uint8) (Frame, error) {
	plain := d.session.BuildPackedAuto(opcode, payload, seqTag)
	return d.exchange(ctx, plain, opcode, plain[2])
}

func (d *Device) requestPackedTag(ctx context.Context, opcode byte, payload []byte, lengthTag, seqTag uint8, wait bool) (Frame, error) {
	plain := d.session.BuildPacked(opcode, payload, lengthTag, seqTag)
	if !wait {
		return Frame{}, d.writePlain(ctx, plain)
	}
	return d.exchange(ctx, plain, opcode, plain[2])
}

func (d *Device) exchange(ctx context.Context, plain []byte, opcode, seq byte) (Frame, error) {
	select {
	case <-d.closed:
		return Frame{}, ErrClosed
	default:
	}
	w := &waiter{opcode: opcode, ch: make(chan Frame, 1)}
	d.pendingMu.Lock()
	d.pending[seq] = w
	d.pendingMu.Unlock()
	defer func() {
		d.pendingMu.Lock()
		delete(d.pending, seq)
		d.pendingMu.Unlock()
	}()

	if err := d.writePlain(ctx, plain); err != nil {
		return Frame{}, err
	}

	timer := time.NewTimer(d.timeout)
	defer timer.Stop()
	select {
	case f, ok := <-w.ch:
		if !ok {
			return Frame{}, ErrClosed
		}
		return f, nil
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	case <-timer.C:
		return Frame{}, fmt.Errorf("golinker: timeout waiting for opcode 0x%02x seq=0x%02x", opcode, seq)
	case <-d.closed:
		return Frame{}, ErrClosed
	}
}
