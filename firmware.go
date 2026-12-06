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

// firmwareVersionURL is the product firmware endpoint the KeyLinker app uses.
// It is a variable so tests can replace it.
var firmwareVersionURL = "https://gpcloud.smart-one.cn/gamepad/public/index.php"

// FirmwareRelease is the product firmware record returned by KeyLinker's
// update service.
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

// CheckFirmware reads the controller identity and queries the published
// firmware for it.
func (d *Device) CheckFirmware(ctx context.Context) (*FirmwareStatus, error) {
	info, err := d.Info(ctx)
	if err != nil {
		return nil, err
	}
	return CheckFirmware(ctx, info)
}

// CheckFirmware compares info with the latest published firmware.
func CheckFirmware(ctx context.Context, info *DeviceInfo) (*FirmwareStatus, error) {
	if info == nil {
		return nil, fmt.Errorf("golinker: nil device info")
	}
	release, err := FetchFirmware(ctx, info.VID, info.PID, info.Version)
	if err != nil {
		return nil, err
	}
	return &FirmwareStatus{
		Current:       info,
		LatestVersion: release.Version,
		Updated:       compareVersions(info.Version, release.Version) >= 0,
		Release:       release,
	}, nil
}

// FetchFirmware queries the published firmware for a VID/PID and current
// version. An unknown product or an unreachable service returns an error.
func FetchFirmware(ctx context.Context, vid, pid, current string) (*FirmwareRelease, error) {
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
	for i := 0; i < count; i++ {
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
