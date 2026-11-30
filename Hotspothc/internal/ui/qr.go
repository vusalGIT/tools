package ui

import (
	"strings"

	"rsc.io/qr"

	"hotspothc/internal/hotspot"
)

// wifiPayload is the text phones understand as "join this Wi-Fi network".
func wifiPayload(cfg hotspot.Config) string {
	escape := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`).Replace
	return "WIFI:T:WPA;S:" + escape(cfg.SSID) + ";P:" + escape(cfg.Password) + ";;"
}

// qrImage returns a PNG of the join code, or nil when the name or password
// couldn't be used for a hotspot anyway.
func qrImage(cfg hotspot.Config) []byte {
	if cfg.Validate() != nil {
		return nil
	}
	code, err := qr.Encode(wifiPayload(cfg), qr.M)
	if err != nil {
		return nil
	}
	code.Scale = 4
	return code.PNG()
}
