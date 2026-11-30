package apsta

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hotspothc/internal/devices"
)

type fake struct {
	t      *testing.T
	s      *System
	calls  []string
	stdin  []string
	link   string
	units  map[string]bool
	tables map[string]bool
	ufw    []string
	fail   string // commands containing this fail
	drop   string // the station disconnects when a command containing this runs
	now    time.Time
	dump   string // `iw dev hcap0 station dump`
}

const linkUp = "Connected to 4c:d0:cb:00:00:01 (on wlan0)\n\tSSID: Home\n\tfreq: 2412.0\n"

func setup(t *testing.T) (*System, *fake) {
	d := t.TempDir()
	p := func(parts ...string) string { return filepath.Join(append([]string{d}, parts...)...) }
	write := func(path, body string) {
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(body), 0o644)
	}
	write(p("net/wlan0/phy80211/name"), "phy0\n")
	write(p("net/wlan0/address"), "70:1a:b8:00:00:01\n")
	write(p("net/wlan0/carrier_changes"), "1\n")
	write(p("forward"), "0\n")
	write(p("boot"), "boot-1\n")
	write(p("ufw.conf"), "ENABLED=yes\n")
	write(p("bin/tool"), "")
	f := &fake{t: t, link: linkUp, units: map[string]bool{}, tables: map[string]bool{}, now: time.Unix(1000, 0)}
	f.s = &System{Run: f, SysNet: p("net"), ConfDir: p("conf.d"), RunDir: p("run"), StateDir: p("lib"),
		ForwardPath: p("forward"), BootPath: p("boot"), UFWConf: p("ufw.conf"), ReasonPath: p("reason"),
		IW: "iw", IP: "ip", NMCLI: "nmcli", NMBin: "NetworkManager", Hostapd: p("bin/tool"), HostapdCLI: p("bin/tool"),
		Dnsmasq: p("bin/tool"), SystemdRun: p("bin/tool"), Systemctl: "systemctl", NFT: p("bin/tool"), UFW: "ufw",
		Log: "journalctl", Self: "/lib/helper", Sleep: func(time.Duration) {}, Now: func() time.Time { return f.now }}
	return f.s, f
}

func (f *fake) Run(stdin, name string, args ...string) (string, error) {
	tool := name
	if name == f.s.NFT { // every faked binary shares one path; tell them apart by arguments
		switch {
		case len(args) > 0 && strings.HasPrefix(args[0], "--unit="):
			tool = "systemd-run"
		case slices.Contains(args, "status"):
			tool = "hostapd_cli"
		default:
			tool = "nft"
		}
	}
	line := tool + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if stdin != "" {
		f.stdin = append(f.stdin, stdin)
		line += " " + stdin
	}
	if f.drop != "" && strings.Contains(line, f.drop) {
		f.link = "Not connected.\n"
	}
	if f.fail != "" && strings.Contains(line, f.fail) {
		return "", errors.New("injected failure")
	}
	hc := filepath.Join(f.s.SysNet, Iface)
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	switch {
	case line == "iw dev wlan0 link":
		return f.link, nil
	case line == "iw phy phy0 info":
		data, err := os.ReadFile("../hotspot/testdata/ax201.txt")
		return string(data), err
	case line == "iw reg get":
		return "phy#0 (self-managed)\ncountry BR: DFS-UNSET\n", nil
	case tool == "iw" && slices.Contains(args, "add"):
		os.MkdirAll(hc, 0o755)
		os.WriteFile(filepath.Join(hc, "address"), []byte(last+"\n"), 0o644)
	case line == "iw dev hcap0 station dump":
		return f.dump, nil
	case line == "iw dev hcap0 info":
		return "Interface hcap0\n\taddr 72:1a:b8:00:00:01\n\ttype AP\n", nil
	case line == "iw dev hcap0 del":
		os.RemoveAll(hc)
	case line == "nmcli -t -f RUNNING general":
		return "running\n", nil
	case line == "nmcli -t -f DEVICE,STATE device status":
		return "hcap0:unmanaged\n", nil
	case name == "NetworkManager":
		data, _ := os.ReadFile(filepath.Join(f.s.ConfDir, confName))
		return string(data), nil
	case strings.HasPrefix(line, "ip -4 route"):
		return "192.168.100.0/24 dev wlan0\n10.42.42.0/24 dev virbr9\n", nil
	case tool == "systemd-run":
		f.units[strings.TrimPrefix(args[0], "--unit=")] = true
	case strings.HasPrefix(line, "systemctl show"):
		if f.units[last] {
			return "loaded\n", nil
		}
		return "not-found\n", nil
	case strings.HasPrefix(line, "systemctl is-active"):
		if !f.units[last] {
			return "", errors.New("inactive")
		}
	case strings.HasPrefix(line, "systemctl stop"):
		delete(f.units, last)
	case tool == "hostapd_cli":
		return "state=ENABLED\n", nil
	case tool == "nft" && args[0] == "list":
		if !f.tables[args[2]+" "+args[3]] {
			return "", errors.New("No such file")
		}
	case tool == "nft" && args[0] == "delete":
		delete(f.tables, args[2]+" "+args[3])
	case tool == "nft":
		fields := strings.Fields(stdin)
		f.tables[fields[1]+" "+fields[2]] = true
	case tool == "ufw" && slices.Contains(args, "delete"):
		f.ufw = slices.DeleteFunc(f.ufw, func(r string) bool {
			return r == strings.Join(slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "delete" }), " ")
		})
	case tool == "ufw":
		f.ufw = append(f.ufw, strings.Join(args[:len(args)-2], " "))
		return "Rule added\n", nil
	}
	return "", nil
}

var request = Request{Station: "wlan0", SSID: "Test", Password: "s3cret-pass", Share: true}

// clean fails unless the machine is exactly as before and the station was
// never written to.
func (f *fake) clean() {
	f.t.Helper()
	for _, c := range f.calls {
		if strings.Contains(c, "wlan0") && c != "iw dev wlan0 link" {
			f.t.Fatal("touched the station:", c)
		}
		if strings.Contains(c, request.Password) {
			f.t.Fatal("password in argv:", c)
		}
	}
	left := []string{}
	os.Remove(f.s.StatsPath())
	for _, p := range []string{filepath.Join(f.s.SysNet, Iface), f.s.ConfDir, f.s.RunDir, f.s.recordPath()} {
		if exists(p) {
			left = append(left, p)
		}
	}
	if len(left)+len(f.units)+len(f.tables)+len(f.ufw) != 0 || f.s.read(f.s.ForwardPath) != "0" {
		f.t.Fatal("leftovers:", left, f.units, f.tables, f.ufw, f.s.read(f.s.ForwardPath))
	}
}

func TestStartAndStop(t *testing.T) {
	s, f := setup(t)
	if err := s.Start(request); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Load()
	if r == nil || !r.Ready || r.Subnet != "192.168.42.0/24" || len(r.UFW) != 3 || !f.units[watchUnit] {
		t.Fatalf("%+v %v", r, f.units)
	}
	conf, err := os.ReadFile(filepath.Join(s.RunDir, "hostapd.conf"))
	info, _ := os.Stat(filepath.Join(s.RunDir, "hostapd.conf"))
	if err != nil || info.Mode().Perm() != 0o600 || !strings.Contains(string(conf), "channel=1\n") || !strings.Contains(string(conf), "ssid2=54657374\n") {
		t.Fatal(string(conf), err)
	}
	if strings.Contains(s.read(s.recordPath()), request.Password) {
		t.Fatal("password in the record")
	}
	if !f.tables[natTable] || s.read(s.ForwardPath) != "1" {
		t.Fatal("no sharing", f.tables)
	}
	if s.Start(request) == nil {
		t.Fatal("double start")
	}
	if err := s.Down(false); err != nil {
		t.Fatal(err)
	}
	f.clean()
}

func TestLocalOnly(t *testing.T) {
	s, f := setup(t)
	req := request
	req.Share = false
	if err := s.Start(req); err != nil {
		t.Fatal(err)
	}
	if f.tables[natTable] || !f.tables[blockTable] || s.read(s.ForwardPath) != "0" || len(f.ufw) != 2 {
		t.Fatal(f.tables, f.ufw)
	}
	if err := s.Down(false); err != nil {
		t.Fatal(err)
	}
	f.clean()
}

func TestFailureAtEveryStepRollsBack(t *testing.T) {
	for _, at := range []string{"reload conf", "interface add", "hcap0 info", "--unit=" + hostapdUnit, "hostapd_cli",
		"addr add", "port 67", "route allow", "--unit=" + dnsmasqUnit, "masquerade", "--unit=" + watchUnit} {
		t.Run(at, func(t *testing.T) {
			s, f := setup(t)
			f.fail = at
			if at == "reload conf" || at == "port 67" { // fail once; cleanup runs the same command
				s.Run = &once{fake: f}
			}
			if err := s.Start(request); err == nil {
				t.Fatal("no error")
			}
			f.clean()
		})
	}
}

type once struct{ *fake }

func (o *once) Run(in, name string, args ...string) (string, error) {
	out, err := o.fake.Run(in, name, args...)
	if err != nil && err.Error() == "injected failure" {
		o.fail = ""
	}
	return out, err
}

func TestStationLossDuringStart(t *testing.T) {
	for _, at := range []string{"reload conf", "interface add", "--unit=" + hostapdUnit, "masquerade"} {
		s, f := setup(t)
		f.drop = at
		if err := s.Start(request); err == nil || !strings.Contains(err.Error(), "dəyişdi") {
			t.Fatal(at, err)
		}
		f.clean()
	}
}

func TestRefusesExistingResources(t *testing.T) {
	for name, prepare := range map[string]func(*System, *fake){
		"interface":    func(s *System, _ *fake) { os.MkdirAll(filepath.Join(s.SysNet, Iface), 0o755) },
		"unit":         func(_ *System, f *fake) { f.units[dnsmasqUnit] = true },
		"table":        func(_ *System, f *fake) { f.tables[natTable] = true },
		"disconnected": func(_ *System, f *fake) { f.link = "Not connected.\n" },
	} {
		s, f := setup(t)
		prepare(s, f)
		if s.Start(request) == nil {
			t.Fatal("accepted", name)
		}
		for _, c := range f.calls {
			for _, bad := range []string{"reload", "interface add", "systemctl stop", " del", "delete", "ufw"} {
				if strings.Contains(c, bad) {
					t.Fatal(name, "changed:", c)
				}
			}
		}
	}
	s, _ := setup(t)
	if s.Start(Request{Station: "wlan0", SSID: "x", Password: "short"}) == nil {
		t.Fatal("bad password accepted")
	}
}

func TestWatcherStopsWhenStationMoves(t *testing.T) {
	for _, link := range []string{"Not connected.\n", strings.Replace(linkUp, "2412.0", "2437", 1), strings.Replace(linkUp, "Home", "Other", 1)} {
		s, f := setup(t)
		if err := s.Start(request); err != nil {
			t.Fatal(err)
		}
		f.link = link
		if reason := s.Watch(); !strings.Contains(reason, "dayandırıldı") {
			t.Fatal(reason)
		}
		if err := s.Down(true); err != nil {
			t.Fatal(err)
		}
		if !f.units[watchUnit] {
			t.Fatal("watcher stopped its own unit")
		}
		delete(f.units, watchUnit)
		f.clean()
	}
}

func TestWatcherDeadlineAndDeadDaemon(t *testing.T) {
	s, f := setup(t)
	req := request
	req.MaxSeconds = 60
	if err := s.Start(req); err != nil {
		t.Fatal(err)
	}
	s.Sleep = func(time.Duration) { f.now = f.now.Add(30 * time.Second) }
	if reason := s.Watch(); !strings.Contains(reason, "müddəti") {
		t.Fatal(reason)
	}
	delete(f.units, hostapdUnit)
	if reason := s.Watch(); !strings.Contains(reason, "hostapd") {
		t.Fatal(reason)
	}
}

func TestAfterRebootOnlyFirewallRulesAreRemoved(t *testing.T) {
	s, f := setup(t)
	if err := s.Start(request); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(s.BootPath, []byte("boot-2\n"), 0o644)
	f.calls = nil
	if err := s.Down(false); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "ufw ") {
			t.Fatal("touched volatile state after reboot:", c)
		}
	}
	if len(f.ufw) != 0 || exists(s.recordPath()) {
		t.Fatal(f.ufw)
	}
}

func TestForeignReplacementsSurviveCleanup(t *testing.T) {
	s, f := setup(t)
	if err := s.Start(request); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(s.SysNet, Iface, "address"), []byte("aa:aa:aa:aa:aa:aa\n"), 0o644)
	f.calls = nil
	if s.Down(false) == nil {
		t.Fatal("expected an error")
	}
	if slices.Contains(f.calls, "iw dev hcap0 del") || !exists(s.recordPath()) || !exists(filepath.Join(s.ConfDir, confName)) {
		t.Fatal("removed something that isn't ours", f.calls)
	}
	os.RemoveAll(filepath.Join(s.SysNet, Iface))
	os.WriteFile(filepath.Join(s.ConfDir, confName), []byte("# someone else\n"), 0o644)
	if s.Down(false) == nil || !exists(filepath.Join(s.ConfDir, confName)) {
		t.Fatal("removed a foreign file")
	}
}

func TestPickSubnet(t *testing.T) {
	if p, _ := pickSubnet("10.0.0.0/8 dev x\n"); p.String() != "192.168.42.0/24" {
		t.Fatal(p)
	}
	if p, _ := pickSubnet("default via 1.2.3.4\n0.0.0.0/0 dev x"); p.String() != "10.42.42.0/24" {
		t.Fatal(p)
	}
}

// ufw reports an error when asked to delete a rule that was never added.
func TestCleanupToleratesUnaddedRule(t *testing.T) {
	s, f := setup(t)
	s.Run = &missing{f}
	f.fail = "port 67"
	if s.Start(request) == nil {
		t.Fatal("no error")
	}
	f.clean()
}

type missing struct{ *fake }

func (m *missing) Run(in, name string, args ...string) (string, error) {
	if name == "ufw" && slices.Contains(args, "delete") && slices.Contains(args, "67") {
		return "", errors.New("ERROR: Could not delete non-existent rule")
	}
	return m.fake.Run(in, name, args...)
}

func TestClientLimitIsInHostapdConfig(t *testing.T) {
	conf := hostapdConf(request, 2412, "", "/run/x")
	if !strings.Contains(conf, "max_num_sta=8\n") {
		t.Fatal(conf)
	}
}

func TestTrafficIsCollectedAndSurvivesRestart(t *testing.T) {
	s, f := setup(t)
	const mac = "7a:bb:8c:b7:36:86"
	total := func() (uint64, uint64) {
		l, err := devices.LoadLedger(s.StatsPath())
		if err != nil || l.Devices[mac] == nil {
			t.Fatal(l, err)
		}
		return l.Devices[mac].Up, l.Devices[mac].Down
	}
	s.Group = os.Getgid()
	for run, want := range []uint64{300, 600} {
		if err := s.Start(request); err != nil {
			t.Fatal(run, err)
		}
		os.WriteFile(filepath.Join(s.RunDir, "leases"), []byte("1 "+mac+" 10.42.42.9 telefon *\n"), 0o644)
		f.dump = "Station " + mac + " (on hcap0)\n\trx bytes:\t100\n\ttx bytes:\t1000\n\tconnected time:\t1 seconds\n"
		ticks := 0
		s.Sleep = func(time.Duration) {
			if ticks++; ticks == 1 {
				f.link = "Not connected.\n" // ends the watcher after the sample
				// Counters move after the last periodic sample.
				f.dump = strings.Replace(f.dump, "bytes:\t100\n", "bytes:\t300\n", 1)
			}
		}
		s.Watch()
		if err := s.Down(true); err != nil { // takes a final sample
			t.Fatal(err)
		}
		s.Sleep, f.link = func(time.Duration) {}, linkUp
		delete(f.units, watchUnit)
		if up, down := total(); up != want || down != uint64(run+1)*1000 {
			t.Fatal("run", run, up, down)
		}
	}
	if info, _ := os.Stat(s.StatsPath()); info.Mode().Perm() != 0o640 {
		t.Fatal(info.Mode())
	}
}
