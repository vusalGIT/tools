package probe

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hotspothc/internal/system"
)

const (
	connected = "Connected to 4c:d0:cb:00:00:01 (on wlan0)\n\tSSID: Home\n\tfreq: 2412.0\n"
	staMAC    = "70:1a:b8:00:00:01"
)

type fake struct {
	t       *testing.T
	p       *Probe
	calls   []string
	link    string
	managed bool // NetworkManager ignores the unmanaged rule
	upErr   bool
	delErr  bool
	dropOn  string // the link is lost when this command runs
	flapOn  string // the link drops and returns during this command
	panicOn string
	addErr  string // "ours" or "foreign": iw fails but an interface exists
	ignore  bool   // the driver ignores the requested MAC
	noSet   bool   // ... and setting it later has no effect
	states  []string
	mac     string
}

func setup(t *testing.T) (*Probe, *fake) {
	d := t.TempDir()
	net := filepath.Join(d, "net")
	os.MkdirAll(filepath.Join(net, "wlan0", "phy80211"), 0o755)
	os.WriteFile(filepath.Join(net, "wlan0", "phy80211", "name"), []byte("phy0\n"), 0o644)
	os.WriteFile(filepath.Join(net, "wlan0", "address"), []byte(staMAC+"\n"), 0o644)
	f := &fake{t: t, link: connected, mac: "72:1a:b8:00:00:01"}
	os.WriteFile(filepath.Join(net, "wlan0", "carrier_changes"), []byte("1\n"), 0o644)
	f.p = &Probe{Run: f, SysNet: net, ConfDir: filepath.Join(d, "conf.d"), IW: "iw", IP: "ip", NMCLI: "nmcli", NMBn: "NetworkManager",
		Sleep: func(time.Duration) {}}
	return f.p, f
}

func (f *fake) Run(_, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if f.dropOn != "" && strings.Contains(line, f.dropOn) {
		f.link = "Not connected.\n"
	}
	hc := filepath.Join(f.p.SysNet, Iface)
	if f.panicOn != "" && strings.Contains(line, f.panicOn) {
		panic("crash")
	}
	if f.flapOn != "" && strings.Contains(line, f.flapOn) {
		os.WriteFile(filepath.Join(f.p.SysNet, "wlan0", "carrier_changes"), []byte("3\n"), 0o644)
	}
	create := func(mac, index string) {
		os.MkdirAll(hc, 0o755)
		os.WriteFile(filepath.Join(hc, "address"), []byte(mac+"\n"), 0o644)
		os.WriteFile(filepath.Join(hc, "ifindex"), []byte(index+"\n"), 0o644)
	}
	switch {
	case line == "iw dev wlan0 link":
		return f.link, nil
	case line == "iw phy phy0 info":
		data, err := os.ReadFile("../hotspot/testdata/ax201.txt")
		return string(data), err
	case line == "nmcli -t -f RUNNING general":
		return "running\n", nil
	case line == "NetworkManager --print-config":
		data, _ := os.ReadFile(filepath.Join(f.p.ConfDir, confName))
		return strings.Replace(string(data), "+=", "=", 1), nil
	case strings.Contains(line, "interface add"):
		switch {
		case f.addErr == "ours":
			create("72:1a:b8:00:00:01", "7")
			return "", errors.New("timeout")
		case f.addErr == "foreign":
			create("aa:aa:aa:aa:aa:aa", "7")
			return "", errors.New("File exists")
		case f.ignore:
			f.mac = staMAC
		}
		create(f.mac, "7")
	case strings.HasPrefix(line, "ip link set dev hcap0 address"):
		if !f.noSet {
			f.mac = args[len(args)-1]
		}
	case line == "iw dev hcap0 info":
		return "Interface hcap0\n\taddr " + f.mac + "\n\ttype AP\n", nil
	case line == "nmcli -t -f DEVICE,STATE device status":
		if len(f.states) > 0 {
			state := f.states[0]
			if len(f.states) > 1 {
				f.states = f.states[1:]
			}
			return "hcap0:" + state + "\n", nil
		}
		if f.managed {
			return "hcap0:disconnected\n", nil
		}
		return "wlan0:connected\nhcap0:unmanaged\n", nil
	case line == "ip link set dev hcap0 up" && f.upErr:
		return "", &system.Error{Name: "ip", Code: 2, Output: "Device or resource busy"}
	case line == "iw dev hcap0 del":
		if f.delErr {
			return "", errors.New("del failed")
		}
		os.RemoveAll(hc)
	}
	return "", nil
}

func (f *fake) ran(part string) bool {
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, part) })
}

// check: the station is only ever read, and nothing is left behind.
func (f *fake) check(clean bool) {
	f.t.Helper()
	for _, c := range f.calls {
		if strings.Contains(c, "wlan0") && c != "iw dev wlan0 link" {
			f.t.Fatal("touched the station:", c)
		}
		for _, bad := range []string{"connection ", "disconnect", "device set", "radio ", "ufw", "nft", "hostapd", "dnsmasq"} {
			if strings.Contains(c, bad) {
				f.t.Fatal("out of scope:", c)
			}
		}
	}
	if clean && (exists(filepath.Join(f.p.SysNet, Iface)) || exists(f.p.ConfDir)) {
		f.t.Fatal("leftovers")
	}
}

func TestSuccessAndBusyBothCleanUp(t *testing.T) {
	for _, busy := range []bool{false, true} {
		p, f := setup(t)
		f.upErr = busy
		report, err := p.Execute("wlan0")
		all := strings.Join(report, "\n")
		if err != nil || strings.Contains(all, "busy") != busy || !strings.Contains(all, "əvvəlki kimidir") {
			t.Fatal(all, err)
		}
		if !f.ran("iw phy phy0 interface add hcap0 type __ap addr 72:1a:b8:00:00:01") {
			t.Fatal(f.calls)
		}
		f.check(true)
	}
}

func TestNeverBringsUpAManagedInterface(t *testing.T) {
	p, f := setup(t)
	f.managed = true
	if _, err := p.Execute("wlan0"); err == nil || f.ran("hcap0 up") {
		t.Fatal(err, f.calls)
	}
	f.check(true)
}

func TestStopsWhenLinkChanges(t *testing.T) {
	for _, at := range []string{"reload conf", "interface add", "hcap0 up"} {
		p, f := setup(t)
		f.dropOn = at
		if _, err := p.Execute("wlan0"); err == nil {
			t.Fatal("no error when dropping at", at)
		}
		if at != "hcap0 up" && f.ran("hcap0 up") {
			t.Fatal("continued after the link dropped", f.calls)
		}
		f.check(true)
	}
}

func TestKeepsConfigIfInterfaceCannotBeDeleted(t *testing.T) {
	p, f := setup(t)
	f.delErr = true
	if _, err := p.Execute("wlan0"); err == nil || !strings.Contains(err.Error(), "ROLLBACK") {
		t.Fatal(err)
	}
	if !exists(filepath.Join(p.ConfDir, confName)) {
		t.Fatal("config removed while the interface still exists")
	}
	f.check(false)
}

func TestKeepsExistingDirectory(t *testing.T) {
	p, f := setup(t)
	os.MkdirAll(p.ConfDir, 0o755)
	if _, err := p.Execute("wlan0"); err != nil {
		t.Fatal(err)
	}
	if !exists(p.ConfDir) || exists(filepath.Join(p.ConfDir, confName)) {
		t.Fatal("wrong cleanup")
	}
	f.check(false)
}

func TestPreflightRefusesWithoutChanges(t *testing.T) {
	cases := map[string]func(*Probe, *fake){
		"foreign interface": func(p *Probe, _ *fake) { os.MkdirAll(filepath.Join(p.SysNet, Iface), 0o755) },
		"foreign config": func(p *Probe, _ *fake) {
			os.MkdirAll(p.ConfDir, 0o755)
			os.WriteFile(filepath.Join(p.ConfDir, confName), []byte("mine"), 0o644)
		},
		"not connected": func(_ *Probe, f *fake) { f.link = "Not connected.\n" },
		"no-IR channel": func(_ *Probe, f *fake) { f.link = strings.Replace(connected, "2412.0", "5180", 1) },
	}
	for name, prepare := range cases {
		p, f := setup(t)
		prepare(p, f)
		if _, err := p.Execute("wlan0"); err == nil {
			t.Error("accepted:", name)
		}
		if f.ran("reload") || f.ran("interface add") || f.ran(" del") {
			t.Fatal(name, f.calls)
		}
		if data, err := os.ReadFile(filepath.Join(p.ConfDir, confName)); err == nil && string(data) != "mine" {
			t.Fatal("overwrote a file")
		}
	}
	p, _ := setup(t)
	for _, bad := range []string{"eth0", "../x", "hcap0", "-h"} {
		if _, err := p.Preflight(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestParseLink(t *testing.T) {
	a, ok1 := ParseLink(connected)
	b, ok2 := ParseLink(strings.Replace(connected, "2412.0", "2412", 1))
	if !ok1 || !ok2 || a != b || a.Freq != 2412 || a.SSID != "Home" {
		t.Fatal(a, b)
	}
	if _, ok := ParseLink("Not connected.\n"); ok {
		t.Fatal("disconnected parsed as connected")
	}
}

func TestTransientUnmanagedIsNotEnough(t *testing.T) {
	p, f := setup(t)
	f.states = []string{"unmanaged", "unmanaged", "unavailable"}
	if _, err := p.Execute("wlan0"); err == nil || f.ran("hcap0 up") {
		t.Fatal("brought up an interface NetworkManager took over", err, f.calls)
	}
	f.check(true)
}

func TestBriefDropIsDetected(t *testing.T) {
	p, f := setup(t)
	f.flapOn = "reload conf"
	if _, err := p.Execute("wlan0"); err == nil || f.ran("interface add") {
		t.Fatal("missed a drop and reconnect", err)
	}
	f.check(true)
}

func TestFailedAddThatStillCreated(t *testing.T) {
	p, f := setup(t)
	f.addErr = "ours"
	if _, err := p.Execute("wlan0"); err != nil {
		t.Fatal(err)
	}
	f.check(true)

	p, f = setup(t)
	f.addErr = "foreign"
	if _, err := p.Execute("wlan0"); err == nil {
		t.Fatal("expected rollback warning")
	}
	if f.ran("hcap0 del") || !exists(filepath.Join(p.SysNet, Iface)) || !exists(filepath.Join(p.ConfDir, confName)) {
		t.Fatal("touched an interface that may not be ours", f.calls)
	}
}

// hook runs fn once, just before the first command containing part.
type hook struct {
	*fake
	part string
	fn   func()
}

func (h *hook) Run(in, name string, args ...string) (string, error) {
	if h.fn != nil && strings.Contains(name+" "+strings.Join(args, " "), h.part) {
		h.fn()
		h.fn = nil
	}
	return h.fake.Run(in, name, args...)
}

func TestReplacedObjectsAreNotRemoved(t *testing.T) {
	p, f := setup(t)
	p.Run = &hook{fake: f, part: "hcap0 up", fn: func() {
		os.WriteFile(filepath.Join(p.SysNet, Iface, "ifindex"), []byte("99\n"), 0o644)
	}}
	if _, err := p.Execute("wlan0"); err == nil || f.ran("hcap0 del") {
		t.Fatal("deleted a replaced interface", err, f.calls)
	}

	p, f = setup(t)
	path := filepath.Join(p.ConfDir, confName)
	p.Run = &hook{fake: f, part: "hcap0 up", fn: func() {
		os.WriteFile(path+".new", []byte("someone else's"), 0o644)
		os.Rename(path+".new", path)
	}}
	_, err := p.Execute("wlan0")
	if data, _ := os.ReadFile(path); err == nil || string(data) != "someone else's" {
		t.Fatal("removed a replaced file", err)
	}
}

func TestMACHandling(t *testing.T) {
	p, f := setup(t)
	f.ignore = true
	if _, err := p.Execute("wlan0"); err != nil || !f.ran("ip link set dev hcap0 address 72:1a:b8:00:00:01") {
		t.Fatal(err, f.calls)
	}
	f.check(true)

	p, f = setup(t)
	f.ignore, f.noSet = true, true
	if _, err := p.Execute("wlan0"); err == nil || f.ran("hcap0 up") {
		t.Fatal("brought up with the station's MAC", err)
	}
	f.check(true)

	p, _ = setup(t)
	os.MkdirAll(filepath.Join(p.SysNet, "eth0"), 0o755)
	os.WriteFile(filepath.Join(p.SysNet, "eth0", "address"), []byte("72:1a:b8:00:00:01\n"), 0o644)
	plan, err := p.Preflight("wlan0")
	if err != nil || plan.MAC != "76:1a:b8:00:00:01" {
		t.Fatal(plan.MAC, err)
	}
}

func TestRefusesOtherInterfaceOnSameRadio(t *testing.T) {
	p, f := setup(t)
	dir := filepath.Join(p.SysNet, "p2p-go0", "phy80211")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "name"), []byte("phy0\n"), 0o644)
	if _, err := p.Execute("wlan0"); err == nil || f.ran("reload") {
		t.Fatal(err)
	}
}

func TestRollbackRunsOnPanic(t *testing.T) {
	p, f := setup(t)
	f.panicOn = "hcap0 up"
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected panic")
			}
		}()
		p.Execute("wlan0")
	}()
	f.panicOn = ""
	f.check(true)
}
