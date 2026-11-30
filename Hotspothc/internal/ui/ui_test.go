package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"hotspothc/internal/hotspot"
)

// fakeSystem is a machine with one radio connected to "Home".
type fakeSystem struct {
	mu      sync.Mutex
	apState string
	freq    string
	calls   []string
	stdin   string
}

func (f *fakeSystem) Run(stdin, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	switch {
	case line == "iw dev":
		return "phy#0\n\tInterface wlan0\n\t\tssid Home\n\t\ttype managed\n\t\tchannel 1 (" + f.freq + " MHz)\n", nil
	case line == "iw dev hcap0 info":
		return "type AP\n", nil
	case line == "iw dev hcap0 station dump":
		return "Station 7a:bb:8c:b7:36:86 (on hcap0)\n\trx bytes:\t2048\n\ttx bytes:\t5242880\n\tauthorized:\tyes\n", nil
	case strings.HasPrefix(line, "iw phy"):
		data, err := os.ReadFile("../hotspot/testdata/ax201.txt")
		return string(data), err
	case line == "nmcli -t -f RUNNING general":
		return "running\n", nil
	case line == "nmcli radio wifi":
		return "enabled\n", nil
	case strings.HasPrefix(line, "nmcli -g GENERAL.STATE"):
		return "100 (connected)\nHome\n", nil
	case strings.HasPrefix(line, "nmcli -g GENERAL.TYPE"):
		return "wifi\n", nil
	case strings.HasPrefix(line, "ip -4 route"):
		return "default via 10.0.0.1 dev wlan0\n", nil
	case name == "pkexec" && args[len(args)-1] == "ap-start":
		f.stdin = stdin
		os.WriteFile(f.apState, []byte(`{"ssid":"Test","share":true,"ready":true}`), 0o644)
	case name == "pkexec" && args[len(args)-1] == "ap-stop":
		os.Remove(f.apState)
	}
	return "", nil
}

func (f *fakeSystem) ran(part string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, part) })
}

// TestInteraction presses the real buttons. Run with "make uitest".
func TestInteraction(t *testing.T) {
	if os.Getenv("HOTSPOTHC_UI_TEST") == "" {
		t.Skip("needs a headless GTK display: make uitest")
	}
	d := t.TempDir()
	helper := filepath.Join(d, "helper")
	os.WriteFile(helper, nil, 0o755)
	f := &fakeSystem{apState: filepath.Join(d, "apsta.json"), freq: "2412"}
	mgr := &hotspot.Manager{Run: f, StateDir: filepath.Join(d, "state"), Helper: helper, HelperState: filepath.Join(d, "h.json"),
		UFWConf: filepath.Join(d, "ufw.conf"), Sleep: func(time.Duration) {}, APState: f.apState, APReason: filepath.Join(d, "reason")}
	const mac = "7a:bb:8c:b7:36:86"

	app := gtk.NewApplication(appID+".test", gio.ApplicationNonUnique)
	var w *window
	done := ""
	app.ConnectActivate(func() {
		w = build(app, mgr)
		w.win.Present()
		w.ssid.SetText("Test")
		w.password.SetText("s3cret-pass")

		// Each step waits for its condition, then acts.
		steps := []struct {
			name  string
			ready func() bool
			act   func()
		}{
			{"Start is available beside Wi-Fi", func() bool { return w.plan.Concurrent && w.toggle.Sensitive() }, func() {
				if w.errLabel.Visible() || w.count.Text() != "0/8" {
					t.Error("unexpected message or count:", w.errLabel.Text(), w.count.Text())
				}
				if !w.qrCode.Visible() || !strings.Contains(w.qrShown, "S:Test;P:s3cret-pass") {
					t.Error("QR:", w.qrCode.Visible(), w.qrShown)
				}
				w.password.SetText("short")
				if w.qrCode.Visible() {
					t.Error("QR shown for an unusable password")
				}
				w.password.SetText("s3cret-pass")
				w.toggle.Activate()
			}},
			{"shows running with a device", func() bool { return !w.busy && w.status.Active && w.rows[mac] != nil }, func() {
				r := w.rows[mac]
				if !strings.Contains(f.stdin, `"password":"s3cret-pass"`) || f.ran("s3cret") {
					t.Error("password path:", f.stdin)
				}
				if w.toggle.Label() != "Dayandır" || w.count.Text() != "1/8" || r.name.Text() != mac || r.state.Text() != "● Qoşulu" ||
					!strings.Contains(r.usage.Text(), "5.0 MB") || !strings.Contains(w.total.Text(), "2.0 KB") || w.ssid.Sensitive() {
					t.Error(w.toggle.Label(), w.count.Text(), r.name.Text(), r.state.Text(), r.usage.Text(), w.total.Text())
				}
				r.name.StartEditing()
				r.name.SetText("Mənim telefonum")
				r.name.StopEditing(true)
			}},
			{"name is saved", func() bool { r := w.rows[mac]; return r != nil && r.shown.Custom == "Mənim telefonum" }, func() {
				w.toggle.Activate()
			}},
			{"shows stopped, keeps the device", func() bool {
				return !w.busy && !w.status.Active && w.toggle.Label() == "Başlat" && w.count.Text() == "0/8"
			}, func() {
				if w.rows[mac].name.Text() != "Mənim telefonum" {
					t.Error("name lost:", w.rows[mac].name.Text())
				}
				f.mu.Lock()
				f.freq = "5500" // DFS channel: nothing safe is possible
				f.mu.Unlock()
				w.refresh()
			}},
			{"blocks on DFS", func() bool { return !w.toggle.Sensitive() && w.errLabel.Visible() }, func() {
				if !strings.Contains(w.errLabel.Text(), "5500") {
					t.Error("no reason shown:", w.errLabel.Text())
				}
			}},
		}
		i, ticks := 0, 0
		glib.TimeoutAdd(100, func() bool {
			ticks++
			if i < len(steps) && steps[i].ready() {
				steps[i].act()
				i, ticks = i+1, 0
			} else if i < len(steps) && ticks%20 == 0 {
				w.refresh()
			}
			if i == len(steps) || ticks > 150 {
				if i < len(steps) {
					done = steps[i].name
				}
				app.Quit()
				return false
			}
			return true
		})
	})
	app.Run(nil)
	if done != "" {
		t.Fatalf("stuck at step %q; log calls: %v", done, f.calls)
	}
	if f.ran("disconnect") || f.ran("connection ") {
		t.Fatal("touched NetworkManager connections", f.calls)
	}
}
