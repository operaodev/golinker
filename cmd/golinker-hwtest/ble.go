package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/operaodev/golinker"
	"tinygo.org/x/bluetooth"
)

type bleTransport struct {
	notify chan []byte
	write  bluetooth.DeviceCharacteristic
	dev    bluetooth.Device
}

func openBLE(ctx context.Context, address string) (*bleTransport, error) {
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
	closeOnError := func(err error) (*bleTransport, error) {
		_ = dev.Disconnect()
		return nil, err
	}
	svcUUID, _ := bluetooth.ParseUUID(golinker.ServiceUUID)
	services, err := dev.DiscoverServices([]bluetooth.UUID{svcUUID})
	if err != nil {
		return closeOnError(fmt.Errorf("discover service: %w", err))
	}
	if len(services) == 0 {
		return closeOnError(fmt.Errorf("KeyLinker service not exposed"))
	}
	writeUUID, _ := bluetooth.ParseUUID(golinker.WriteCharUUID)
	notifyUUID, _ := bluetooth.ParseUUID(golinker.NotifyCharUUID)
	chars, err := services[0].DiscoverCharacteristics([]bluetooth.UUID{writeUUID, notifyUUID})
	if err != nil {
		return closeOnError(fmt.Errorf("discover characteristics: %w", err))
	}
	t := &bleTransport{notify: make(chan []byte, 128), dev: dev}
	var foundW, foundN bool
	for _, ch := range chars {
		switch strings.ToLower(ch.UUID().String()) {
		case golinker.WriteCharUUID:
			t.write, foundW = ch, true
		case golinker.NotifyCharUUID:
			foundN = true
			if err := ch.EnableNotifications(t.onNotify); err != nil {
				return closeOnError(fmt.Errorf("enable notifications: %w", err))
			}
		}
	}
	if !foundW || !foundN {
		return closeOnError(fmt.Errorf("write/notify characteristic missing"))
	}
	return t, nil
}

func (t *bleTransport) onNotify(buf []byte) {
	raw := append([]byte(nil), buf...)
	select {
	case t.notify <- raw:
	default:
	}
}

func (t *bleTransport) Write(ctx context.Context, wire []byte) error {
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

func (t *bleTransport) Notifications() <-chan []byte { return t.notify }

func (t *bleTransport) Close() error {
	_ = t.dev.Disconnect()
	return nil
}

func scanBLE(ctx context.Context, duration time.Duration) error {
	adapter := bluetooth.DefaultAdapter
	if err := adapter.Enable(); err != nil {
		return err
	}
	stop := make(chan struct{})
	var once sync.Once
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTimer(duration)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
		once.Do(func() { _ = adapter.StopScan(); close(stop) })
	}()
	fmt.Println("Dispositivos BLE:")
	err := adapter.Scan(func(_ *bluetooth.Adapter, r bluetooth.ScanResult) {
		name := r.LocalName()
		if name != "" {
			fmt.Printf("  %-28s %s  rssi=%d\n", name, r.Address.String(), r.RSSI)
		}
	})
	once.Do(func() { close(stop) })
	<-done
	if err != nil && !strings.Contains(err.Error(), "scanning") {
		return err
	}
	return nil
}
