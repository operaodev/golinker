package golinker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		current string
		latest  string
		want    int
	}{
		{current: "1.13", latest: "1.05", want: 1},
		{current: "1.05", latest: "1.13", want: -1},
		{current: "1.13", latest: "1.13", want: 0},
		{current: "1.13", latest: "1.13.0", want: 0},
		{current: "1.9", latest: "1.10", want: -1},
		{current: "", latest: "1.0", want: -1},
	}

	for _, test := range tests {
		t.Run(test.current+"_"+test.latest, func(t *testing.T) {
			if got := compareVersions(test.current, test.latest); got != test.want {
				t.Fatalf("compareVersions(%q, %q) = %d, want %d", test.current, test.latest, got, test.want)
			}
		})
	}
}

func TestFetchFirmware(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("vid"); got != "1006" {
			t.Errorf("vid = %q, want 1006", got)
		}
		if got := r.URL.Query().Get("pid"); got != "2013" {
			t.Errorf("pid = %q, want 2013", got)
		}
		if got := r.URL.Query().Get("version"); got != "1.13" {
			t.Errorf("version = %q, want 1.13", got)
		}
		fmt.Fprint(w, `{"code":200,"data":{"version":"1.05","mdf":"abc","product_name":"ZXD2320","download_url":"https://example/fw.fot"}}`)
	}))
	defer server.Close()

	previous := firmwareVersionURL
	firmwareVersionURL = server.URL
	t.Cleanup(func() { firmwareVersionURL = previous })

	release, err := FetchFirmware(context.Background(), "1006", "2013", "1.13")
	if err != nil {
		t.Fatalf("FetchFirmware() error = %v", err)
	}
	if release.Version != "1.05" || release.MD5 != "abc" || release.ProductName != "ZXD2320" {
		t.Fatalf("release = %+v", release)
	}
}

func TestFetchFirmwareRejectsBadResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":404,"data":{}}`)
	}))
	defer server.Close()

	previous := firmwareVersionURL
	firmwareVersionURL = server.URL
	t.Cleanup(func() { firmwareVersionURL = previous })

	if _, err := FetchFirmware(context.Background(), "1006", "2013", "1.13"); err == nil {
		t.Fatal("FetchFirmware() accepted an empty response")
	}
}

func TestCheckFirmwareMarksNewerCurrentAsUpdated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":200,"data":{"version":"1.05"}}`)
	}))
	defer server.Close()

	previous := firmwareVersionURL
	firmwareVersionURL = server.URL
	t.Cleanup(func() { firmwareVersionURL = previous })

	status, err := CheckFirmware(context.Background(), &DeviceInfo{VID: "1006", PID: "2013", Version: "1.13"})
	if err != nil {
		t.Fatalf("CheckFirmware() error = %v", err)
	}
	if !status.Updated {
		t.Fatalf("Updated = false for 1.13 vs 1.05")
	}
	if status.LatestVersion != "1.05" {
		t.Fatalf("LatestVersion = %q, want 1.05", status.LatestVersion)
	}
}
