package ui

import (
	"bytes"
	"image/png"
	"testing"

	"hotspothc/internal/hotspot"
)

func TestWifiQR(t *testing.T) {
	cfg := hotspot.Config{SSID: `Ev; "1"`, Password: `a\b:c,d;ef`}
	if got, want := wifiPayload(cfg), `WIFI:T:WPA;S:Ev\; \"1\";P:a\\b\:c\,d\;ef;;`; got != want {
		t.Fatal(got)
	}
	img, err := png.Decode(bytes.NewReader(qrImage(cfg)))
	if err != nil || img.Bounds().Dx() < 120 {
		t.Fatal(err)
	}
	if qrImage(hotspot.Config{SSID: "x", Password: "short"}) != nil {
		t.Fatal("code for an unusable password")
	}
}
