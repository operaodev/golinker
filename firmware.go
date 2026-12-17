package golinker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// firmwareVersionURL is the product firmware endpoint. It is a variable so
// tests can replace it.
var firmwareVersionURL = "https://gpcloud.smart-one.cn/gamepad/public/index.php"

// FirmwareRelease is the product firmware record returned by the update
// service.
type FirmwareRelease struct {
	Version         string `json:"version"`
	VID             string `json:"vid"`
	PID             string `json:"pid"`
	MD5             string `json:"mdf"`
	ProductName     string `json:"product_name"`
	DownloadURL     string `json:"download_url"`
	FileName        string `json:"file_name"`
	FileDisplayName string `json:"file_display_name"`
	IsDebug         int    `json:"is_debug"`
	LogoURL         string `json:"logo_url"`
	PhotoURL        string `json:"photo_url"`
}

// FirmwareStatus compares the connected controller's firmware with the latest
// published release.
type FirmwareStatus struct {
	Current       *DeviceInfo
	LatestVersion string
	Updated       bool
	Release       *FirmwareRelease
}

func (s *FirmwareStatus) clone() *FirmwareStatus {
	if s == nil {
		return nil
	}
	out := *s
	if s.Current != nil {
		current := *s.Current
		current.Raw = append([]byte(nil), s.Current.Raw...)
		out.Current = &current
	}
	if s.Release != nil {
		release := *s.Release
		out.Release = &release
	}
	return &out
}

// startFirmwareFetch launches the identity + HTTP firmware lookup in the
// background when the Device is instantiated.
func (d *Device) startFirmwareFetch() {
	d.firmwareDone = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	d.cancelFirmware = cancel
	d.wg.Add(1)
	go d.loadFirmware(ctx)
}

func (d *Device) loadFirmware(ctx context.Context) {
	defer d.wg.Done()
	defer close(d.firmwareDone)

	info := d.info
	if info == nil {
		d.firmwareErr = fmt.Errorf("golinker: device info not loaded")
		return
	}
	release, err := fetchFirmware(ctx, info.VID, info.PID, info.Version)
	if err != nil {
		d.firmwareErr = err
		return
	}
	d.firmware = &FirmwareStatus{
		Current:       info.clone(),
		LatestVersion: release.Version,
		Updated:       compareVersions(info.Version, release.Version) >= 0,
		Release:       release,
	}
}

// FirmwareDone is closed when the background firmware lookup finishes.
func (d *Device) FirmwareDone() <-chan struct{} {
	if d.firmwareDone == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return d.firmwareDone
}

// ReadFirmware returns the firmware information fetched in the background on
// Open. It waits until the lookup finishes or ctx is canceled.
func (d *Device) ReadFirmware(ctx context.Context) (*FirmwareStatus, error) {
	select {
	case <-d.closed:
		return nil, ErrClosed
	default:
	}
	if d.firmwareDone == nil {
		return nil, fmt.Errorf("golinker: firmware lookup not started")
	}
	select {
	case <-d.firmwareDone:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-d.closed:
		return nil, ErrClosed
	}
	if d.firmwareErr != nil {
		return nil, d.firmwareErr
	}
	if d.firmware == nil {
		return nil, fmt.Errorf("golinker: firmware lookup returned no data")
	}
	return d.firmware.clone(), nil
}

func fetchFirmware(ctx context.Context, vid, pid, current string) (*FirmwareRelease, error) {
	if strings.TrimSpace(vid) == "" || strings.TrimSpace(pid) == "" {
		return nil, fmt.Errorf("golinker: missing firmware vid/pid")
	}

	query := url.Values{}
	query.Set("s", "api/version")
	query.Set("vid", vid)
	query.Set("pid", pid)
	query.Set("version", current)
	query.Set("time", strconv.FormatInt(time.Now().Unix(), 10))
	query.Set("phone", "GoPad")

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, firmwareVersionURL+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 4 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("golinker: firmware service status %d", response.StatusCode)
	}

	var body struct {
		Code int             `json:"code"`
		Data FirmwareRelease `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&body); err != nil {
		return nil, err
	}
	if body.Code != http.StatusOK || strings.TrimSpace(body.Data.Version) == "" {
		return nil, fmt.Errorf("golinker: firmware service returned no version")
	}
	return &body.Data, nil
}

// compareVersions compares dotted numeric versions. It returns -1 when a is
// older, 0 when they are equal and 1 when a is newer.
func compareVersions(a, b string) int {
	left := versionNumbers(a)
	right := versionNumbers(b)
	count := max(len(left), len(right))
	for i := range count {
		var l, r int
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		if l < r {
			return -1
		}
		if l > r {
			return 1
		}
	}
	return 0
}

func versionNumbers(version string) []int {
	var numbers []int
	var current strings.Builder
	flush := func() {
		if current.Len() == 0 {
			return
		}
		value, err := strconv.Atoi(current.String())
		if err == nil {
			numbers = append(numbers, value)
		}
		current.Reset()
	}
	for _, r := range version {
		if r >= '0' && r <= '9' {
			current.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return numbers
}

// RawRequest sends a simple request and returns the raw response payload.
// It is an escape hatch for diagnostics and experimental commands.
func (d *Device) RawRequest(ctx context.Context, opcode byte, payload []byte) ([]byte, error) {
	var out []byte
	err := d.submit(ctx, func() error {
		f, err := d.requestSimple(ctx, opcode, payload, true)
		if err != nil {
			return err
		}
		out = append([]byte(nil), f.Payload...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
