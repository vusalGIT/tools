package helper

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hotspothc/internal/devices"
)

type fake struct {
	calls []string
	fail  string
}

func (f *fake) Run(stdin, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if f.fail != "" && strings.Contains(line, f.fail) {
		return "", os.ErrPermission
	}
	if strings.Contains(line, "port 53 comment") {
		return "Skipping adding existing rule\n", nil
	}
	return "Rule added\n", nil
}

func setup(t *testing.T) (*Helper, *fake) {
	d := t.TempDir()
	f := &fake{}
	net := filepath.Join(d, "net")
	os.MkdirAll(filepath.Join(net, "wlan0", "phy80211"), 0o755)
	os.WriteFile(filepath.Join(d, "ufw.conf"), []byte("ENABLED=yes\n"), 0o644)
	return &Helper{Run: f, SysNet: net, StateDir: filepath.Join(d, "run"), UFWConf: filepath.Join(d, "ufw.conf"),
		UFW: "ufw", NF: "nft",
		IW: "iw", SystemdRun: "systemd-run", Systemctl: "systemctl", Self: "/lib/helper", Sleep: func(time.Duration) {}}, f
}

func TestUpDownOnlyRemovesWhatItAdded(t *testing.T) {
	h, f := setup(t)
	if err := h.Up("wlan0", false); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err := h.Down(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(f.calls, "\n")
	if !strings.Contains(all, "ufw delete allow in on wlan0 to any port 67") ||
		strings.Contains(all, "port 53") || // pre-existing rule stays
		!strings.Contains(all, "systemctl stop hotspothc-limit.service") ||
		!strings.Contains(all, "nft delete table inet hotspothc") {
		t.Fatal(all)
	}
	f.calls = nil
	if err := h.Down(); err != nil || len(f.calls) != 0 {
		t.Fatal("second down must do nothing", err, f.calls)
	}
}

func TestRejectsBadInput(t *testing.T) {
	h, f := setup(t)
	for _, iface := range []string{"eth0", "../x", "-h", "", "wlan0/../wlan0"} {
		if h.Up(iface, true) == nil {
			t.Errorf("accepted %q", iface)
		}
	}
	if len(f.calls) != 0 {
		t.Fatal(f.calls)
	}
}

func TestFailureRollsBack(t *testing.T) {
	h, f := setup(t)
	f.fail = "route allow"
	if h.Up("wlan0", true) == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "ufw delete allow in on wlan0") {
		t.Fatal("earlier rule not removed", f.calls)
	}
	if _, err := os.Stat(h.recordPath()); err == nil {
		t.Fatal("record left behind")
	}
}

func TestAddedOnlyClaimsNewRules(t *testing.T) {
	for out, want := range map[string]bool{
		"Rule added\nRule added (v6)\n":                    true,
		"Rules updated\nRules updated (v6)\n":              true,
		"Skipping adding existing rule\nRule added (v6)\n": false,
		"Rule updated\nRule updated (v6)\n":                false,
		"Skipping adding existing rule\n":                  false,
	} {
		if Added(out) != want {
			t.Errorf("added(%q) != %v", out, want)
		}
	}
}

// The record is on disk, so rules can be removed after a reboot.
func TestDownFromRecordRemovesRouteRule(t *testing.T) {
	h, f := setup(t)
	if err := h.Up("wlan0", true); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if err := h.Down(); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(f.calls, "\n"); !strings.Contains(all, "ufw route delete allow in on wlan0") {
		t.Fatal(all)
	}
}

type apStations struct {
	calls []string
	alive int
}

func (a *apStations) Run(_, name string, args ...string) (string, error) {
	a.calls = append(a.calls, name+" "+strings.Join(args, " "))
	switch args[len(args)-1] {
	case "info":
		if a.alive--; a.alive >= 0 {
			return "type AP\n", nil
		}
		return "type managed\n", nil
	case "dump":
		out := ""
		for i := range 10 {
			out += fmt.Sprintf("Station 02:00:00:00:00:%02x (on wlan0)\n\tconnected time:\t%d seconds\n", i, 100-i)
		}
		return out, nil
	}
	return "", nil
}

func TestClientLimitRemovesOnlyTheNewest(t *testing.T) {
	h, _ := setup(t)
	a := &apStations{alive: 1}
	h.Run = a
	if err := h.EnforceLimit("wlan0"); err != nil {
		t.Fatal(err)
	}
	var kicked []string
	for _, c := range a.calls {
		if strings.Contains(c, "station del") {
			kicked = append(kicked, c[strings.LastIndex(c, " ")+1:])
		}
	}
	slices.Sort(kicked)
	if !slices.Equal(kicked, []string{"02:00:00:00:00:08", "02:00:00:00:00:09"}) {
		t.Fatal(kicked)
	}
	if h.EnforceLimit("eth0") == nil {
		t.Fatal("accepted a wired interface")
	}
	eight := make([]devices.Station, devices.MaxClients)
	for i := range eight {
		eight[i].Authorized = true
	}
	if len(Surplus(eight)) != 0 {
		t.Fatal("kicked within the limit")
	}
}
