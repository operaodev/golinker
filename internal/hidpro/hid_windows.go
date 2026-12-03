//go:build windows

// Package hidpro is a small Windows HID reader used only by the hardware test.
// It is not part of the reusable protocol library.
package hidpro

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	hidDLL   = windows.NewLazySystemDLL("hid.dll")
	setupapi = windows.NewLazySystemDLL("setupapi.dll")
	// kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	procGetCaps  = hidDLL.NewProc("HidP_GetCaps")
	procGetAttr  = hidDLL.NewProc("HidD_GetAttributes")
	procGetPrep  = hidDLL.NewProc("HidD_GetPreparsedData")
	procFreePrep = hidDLL.NewProc("HidD_FreePreparsedData")
	procSetOut   = hidDLL.NewProc("HidD_SetOutputReport")
	procGetClass = setupapi.NewProc("SetupDiGetClassDevsW")
	procEnumIf   = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procGetIf    = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procDestroy  = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
)

var hidGUID = windows.GUID{Data1: 0x4d1e55b2, Data2: 0xf16f, Data3: 0x11cf, Data4: [8]byte{0x88, 0xcb, 0x00, 0x11, 0x11, 0x00, 0x00, 0x30}}

const (
	digcfPresent         = 0x00000002
	digcfDeviceInterface = 0x00000010
	genericRead          = 0x80000000
	genericWrite         = 0x40000000
	fileShareRead        = 0x00000001
	fileShareWrite       = 0x00000002
	openExisting         = 3
	invalidHandleValue   = ^uintptr(0)
	hidpStatusSuccess    = 0x00110000
)

type devInterfaceData struct {
	Size               uint32
	InterfaceClassGuid windows.GUID
	Flags              uint32
	Reserved           uintptr
}

type hidAttributes struct {
	Size          uint32
	VendorID      uint16
	ProductID     uint16
	VersionNumber uint16
}

type hidCaps struct {
	Usage                     uint16
	UsagePage                 uint16
	InputReportByteLength     uint16
	OutputReportByteLength    uint16
	FeatureReportByteLength   uint16
	Reserved                  [17]uint16
	NumberLinkCollectionNodes uint32
	NumberInputButtonCaps     uint32
	NumberInputValueCaps      uint32
	NumberInputDataIndices    uint32
	NumberOutputButtonCaps    uint32
	NumberOutputValueCaps     uint32
	NumberOutputDataIndices   uint32
	NumberFeatureButtonCaps   uint32
	NumberFeatureValueCaps    uint32
	NumberFeatureDataIndices  uint32
}

// Report is one HID input report including report ID at Data[0].
type Report struct {
	Time time.Time
	Data []byte
}

// Device is an open HID collection.
type Device struct {
	handle    windows.Handle
	Path      string
	VendorID  uint16
	ProductID uint16
	InputLen  int
	OutputLen int
	reports   chan Report
	closeOnce sync.Once
	done      chan struct{}
}

type candidate struct {
	path      string
	vendorID  uint16
	productID uint16
	inputLen  int
	outputLen int
	usagePage uint16
	usage     uint16
}

// enumerate returns all present HID collections.
func enumerate() ([]candidate, error) {
	info, _, err := procGetClass.Call(uintptr(unsafe.Pointer(&hidGUID)), 0, 0, digcfPresent|digcfDeviceInterface)
	if info == invalidHandleValue || info == 0 {
		return nil, fmt.Errorf("SetupDiGetClassDevs: %w", err)
	}
	defer procDestroy.Call(info)
	var out []candidate
	for index := uint32(0); ; index++ {
		did := devInterfaceData{Size: uint32(unsafe.Sizeof(devInterfaceData{}))}
		ok, _, _ := procEnumIf.Call(info, 0, uintptr(unsafe.Pointer(&hidGUID)), uintptr(index), uintptr(unsafe.Pointer(&did)))
		if ok == 0 {
			break
		}
		var required uint32
		_, _, _ = procGetIf.Call(info, uintptr(unsafe.Pointer(&did)), 0, 0, uintptr(unsafe.Pointer(&required)), 0)
		if required == 0 {
			continue
		}
		buf := make([]byte, required)
		cbSize := uint32(8)
		if unsafe.Sizeof(uintptr(0)) == 4 {
			cbSize = 6
		}
		*(*uint32)(unsafe.Pointer(&buf[0])) = cbSize
		ok, _, _ = procGetIf.Call(info, uintptr(unsafe.Pointer(&did)), uintptr(unsafe.Pointer(&buf[0])), uintptr(required), 0, 0)
		if ok == 0 {
			continue
		}
		path := windows.UTF16PtrToString((*uint16)(unsafe.Pointer(&buf[4])))
		if path == "" {
			continue
		}
		h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), genericRead|genericWrite, fileShareRead|fileShareWrite, nil, openExisting, 0, 0)
		if err != nil {
			continue
		}
		var attrs hidAttributes
		attrs.Size = uint32(unsafe.Sizeof(attrs))
		okAttr, _, _ := procGetAttr.Call(uintptr(h), uintptr(unsafe.Pointer(&attrs)))
		var prep uintptr
		okPrep, _, _ := procGetPrep.Call(uintptr(h), uintptr(unsafe.Pointer(&prep)))
		var caps hidCaps
		okCaps := uintptr(0)
		if okPrep != 0 && prep != 0 {
			okCaps, _, _ = procGetCaps.Call(prep, uintptr(unsafe.Pointer(&caps)))
			procFreePrep.Call(prep)
		}
		windows.CloseHandle(h)
		if okAttr == 0 || okCaps != hidpStatusSuccess {
			continue
		}
		out = append(out, candidate{
			path: path, vendorID: attrs.VendorID, productID: attrs.ProductID,
			inputLen: int(caps.InputReportByteLength), outputLen: int(caps.OutputReportByteLength),
			usagePage: caps.UsagePage, usage: caps.Usage,
		})
	}
	return out, nil
}

// Open opens the first HID collection matching VID/PID with a non-empty input
// report. If productID is 0, only the vendor ID is matched.
func Open(vendorID, productID uint16) (*Device, error) {
	all, err := enumerate()
	if err != nil {
		return nil, err
	}
	var chosen *candidate
	for i := range all {
		c := &all[i]
		if c.vendorID != vendorID || (productID != 0 && c.productID != productID) || c.inputLen <= 0 {
			continue
		}
		if chosen == nil || c.inputLen > chosen.inputLen {
			chosen = c
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("HID device %04x:%04x not found", vendorID, productID)
	}
	return openCandidate(chosen)
}

// OpenGamepad selects a connected HID gamepad collection from its HID usage
// rather than from a hard-coded VID/PID. If no Gamepad usage is present, it
// falls back to the connected collection with the largest input report.
func OpenGamepad() (*Device, error) {
	all, err := enumerate()
	if err != nil {
		return nil, err
	}
	var chosen *candidate
	for i := range all {
		c := &all[i]
		if c.inputLen <= 0 {
			continue
		}
		isGamepad := c.usagePage == 1 && (c.usage == 4 || c.usage == 5 || c.usage == 8)
		if chosen == nil ||
			(isGamepad && !(chosen.usagePage == 1 && (chosen.usage == 4 || chosen.usage == 5 || chosen.usage == 8))) ||
			(isGamepad == (chosen.usagePage == 1 && (chosen.usage == 4 || chosen.usage == 5 || chosen.usage == 8)) && c.inputLen > chosen.inputLen) {
			chosen = c
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("connected HID gamepad collection not found")
	}
	return openCandidate(chosen)
}

func openCandidate(chosen *candidate) (*Device, error) {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(chosen.path), genericRead|genericWrite, fileShareRead|fileShareWrite, nil, openExisting, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("open HID %s: %w", chosen.path, err)
	}
	d := &Device{
		handle: h, Path: chosen.path, VendorID: chosen.vendorID, ProductID: chosen.productID,
		InputLen: chosen.inputLen, OutputLen: chosen.outputLen,
		reports: make(chan Report, 256), done: make(chan struct{}),
	}
	go d.readLoop()
	return d, nil
}

func (d *Device) readLoop() {
	defer close(d.reports)
	buf := make([]byte, d.InputLen)
	for {
		var n uint32
		err := windows.ReadFile(d.handle, buf, &n, nil)
		if err != nil {
			return
		}
		if n == 0 {
			continue
		}
		data := append([]byte(nil), buf[:n]...)
		select {
		case d.reports <- Report{Time: time.Now(), Data: data}:
		case <-d.done:
			return
		default:
		}
	}
}

// Reports returns input reports. The channel closes when the handle fails.
func (d *Device) Reports() <-chan Report { return d.reports }

// Write sends an output report. Report ID must be Data[0].
func (d *Device) Write(data []byte) error {
	if len(data) == 0 {
		return errors.New("empty HID report")
	}
	n := d.OutputLen
	if n < len(data) {
		n = len(data)
	}
	buf := make([]byte, n)
	copy(buf, data)
	var wrote uint32
	writeErr := windows.WriteFile(d.handle, buf, &wrote, nil)
	if writeErr == nil {
		return nil
	}
	// Some Windows HID stacks reject WriteFile for output reports but accept
	// HidD_SetOutputReport. Report ID is still Data[0].
	ok, _, setErr := procSetOut.Call(uintptr(d.handle), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if ok != 0 {
		return nil
	}
	return fmt.Errorf("WriteFile: %v; HidD_SetOutputReport: %v", writeErr, setErr)
}

// Close stops the reader and closes the HID handle.
func (d *Device) Close() error {
	var err error
	d.closeOnce.Do(func() {
		close(d.done)
		err = windows.CloseHandle(d.handle)
	})
	return err
}

// EnableIMUAndRumble sends the Switch Pro initialization subcommands. Some
// Windows HID stacks do not expose an output report and return an error.
func (d *Device) EnableIMUAndRumble() error {
	neutral := []byte{0x00, 0x01, 0x40, 0x40, 0x00, 0x01, 0x40, 0x40}
	send := func(sub, data byte) error {
		buf := make([]byte, 49)
		buf[0] = 0x01
		copy(buf[1:9], neutral)
		buf[9], buf[10] = sub, data
		return d.Write(buf)
	}
	for _, hs := range []byte{0x01, 0x02} {
		buf := make([]byte, 49)
		buf[0], buf[1] = 0x80, hs
		if err := d.Write(buf); err != nil {
			return err
		}
		time.Sleep(70 * time.Millisecond)
	}
	if err := send(0x03, 0x30); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	if err := send(0x40, 0x01); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	if err := send(0x48, 0x01); err != nil {
		return err
	}
	return nil
}

// Rumble emits standard Switch Pro 0x10 output reports for a duration.
func (d *Device) Rumble(left, right float64, duration time.Duration) error {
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
	leftData := encodeRumble(left)
	rightData := encodeRumble(right)
	deadline := time.Now().Add(duration)
	var seq byte
	for time.Now().Before(deadline) {
		buf := make([]byte, 49)
		buf[0], buf[1] = 0x10, seq
		copy(buf[2:6], leftData[:])
		copy(buf[6:10], rightData[:])
		if err := d.Write(buf); err != nil {
			return err
		}
		seq++
		time.Sleep(40 * time.Millisecond)
	}
	neutral := make([]byte, 49)
	neutral[0], neutral[1] = 0x10, seq
	copy(neutral[2:6], []byte{0x00, 0x01, 0x40, 0x40})
	copy(neutral[6:10], []byte{0x00, 0x01, 0x40, 0x40})
	return d.Write(neutral)
}

func encodeRumble(amp float64) [4]byte {
	if amp <= 0 {
		return [4]byte{0x00, 0x01, 0x40, 0x40}
	}
	// Values used by the common Switch Pro HD-rumble encoders. The format packs
	// low/high frequency amplitudes into two 16-bit fields; a full-strength
	// frame is reliable for a presence test.
	if amp >= 0.6 {
		return [4]byte{0x28, 0x88, 0x60, 0x60}
	}
	if amp >= 0.3 {
		return [4]byte{0x40, 0x40, 0x40, 0x40}
	}
	return [4]byte{0x00, 0x01, 0x80, 0x40}
}
