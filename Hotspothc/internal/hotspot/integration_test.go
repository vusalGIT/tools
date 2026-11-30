package hotspot

import (
	"os"
	"strings"
	"testing"

	"hotspothc/internal/system"
)

// TestRealNMProfile checks the profile arguments against the installed
// NetworkManager. It adds an in-memory profile, never activates it, and
// deletes it. Opt in: HOTSPOTHC_NM_TEST=wlan0 go test ./internal/hotspot
func TestRealNMProfile(t *testing.T) {
	iface := os.Getenv("HOTSPOTHC_NM_TEST")
	if iface == "" {
		t.Skip("set HOTSPOTHC_NM_TEST=<wifi interface>")
	}
	run := system.Exec{}
	uuid := newUUID()
	args := addArgs(Config{SSID: "hotspothc test ə", Hidden: true}, Plan{Interface: iface, Band: "bg", Channel: 1}, uuid)
	if _, err := run.Run("", "nmcli", args...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := run.Run("", "nmcli", "connection", "delete", "uuid", uuid); err != nil {
			t.Error(err)
		}
	})
	out, err := run.Run("", "nmcli", "-f", "connection.autoconnect,802-11-wireless.ssid,802-11-wireless-security.psk-flags,ipv4.method,GENERAL.STATE", "connection", "show", "uuid", uuid)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + out)
	file, err := run.Run("", "nmcli", "-g", "UUID,FILENAME", "connection", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(file, "\n") {
		if strings.HasPrefix(line, uuid) {
			t.Log(line)
			if strings.Contains(line, ":/etc/") {
				t.Error("profile was written to disk under /etc")
			}
		}
	}
}
