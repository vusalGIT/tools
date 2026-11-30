package hotspot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hotspothc/internal/system"
)

const dev = `phy#0
	Unnamed/non-netdev interface
		wdev 0x2
		type P2P-device
	Interface wlan0
		ssid Home
		type managed
		channel 1 (2412 MHz), width: 20 MHz
`

func ax201(t *testing.T) string {
	data, err := os.ReadFile("testdata/ax201.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestParse(t *testing.T) {
	list := ParseDev(dev)
	if len(list) != 1 || list[0] != (Interface{Name: "wlan0", Phy: "phy0", Type: "managed", SSID: "Home", Freq: 2412}) {
		t.Fatalf("%+v", list)
	}
	c := ParseCapability(ax201(t))
	if !c.AP || !c.Concurrent || !c.SameChannel || !slices.Contains(c.APFreqs, 2412) || slices.Contains(c.APFreqs, 5180) {
		t.Fatalf("%+v", c)
	}
	no := ParseCapability("Supported interface modes:\n * managed\n * AP\nvalid interface combinations:\n * #{ managed, AP } <= 1,\n   total <= 1, #channels <= 1\n")
	if !no.AP || no.Concurrent {
		t.Fatalf("%+v", no)
	}
}

func TestValidate(t *testing.T) {
	ok := Config{SSID: "Ev şəbəkəsi", Password: "password1"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []Config{
		{SSID: "", Password: "password1"},
		{SSID: strings.Repeat("a", 33), Password: "password1"},
		{SSID: "a", Password: "short"},
		{SSID: "a", Password: "line\nbreak1"},
		{SSID: "a", Password: " padded-pw "},
		{SSID: "a", Password: "password1", Band: "x"},
	} {
		if c.Validate() == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestPlan(t *testing.T) {
	env := Environment{
		Base:        Interface{Name: "wlan0", Phy: "phy0", Type: "managed"},
		Cap:         ParseCapability(ax201(t)),
		Uplinks:     []Uplink{{"enp4s0", "ethernet"}},
		HelperReady: true,
	}
	cfg := Config{Share: true, Band: "auto"}
	p, err := MakePlan(cfg, env)
	if err != nil || !p.UseHelper || p.Interface != "wlan0" || !strings.Contains(p.Summary(), "enp4s0 (Ethernet/USB)") {
		t.Fatalf("%+v %v", p, err)
	}

	busy := env
	busy.Busy = "wlan0 is connected"
	busy.Base.SSID, busy.Base.Freq = "Home", 2412
	busy.ToolsReady, busy.Alone = true, true
	c, err := MakePlan(cfg, busy)
	if err != nil || !c.Concurrent || c.Interface != APInterface || c.Station != "wlan0" || c.Channel != 1 || !strings.Contains(c.Summary(), "saxlanılacaq") {
		t.Fatalf("concurrent: %+v %v", c, err)
	}
	for name, spoil := range map[string]func(*Environment){
		"no AP+STA": func(e *Environment) { e.Cap.Concurrent = false },
		"DFS":       func(e *Environment) { e.Base.Freq = 5500 },
		"no tools":  func(e *Environment) { e.ToolsReady = false },
		"no helper": func(e *Environment) { e.HelperReady = false },
		"crowded":   func(e *Environment) { e.Alone = false },
	} {
		e := busy
		spoil(&e)
		if _, err := MakePlan(cfg, e); !errors.Is(err, ErrWouldDisconnect) {
			t.Fatal(name, err)
		}
	}

	ownOnly := env
	ownOnly.Uplinks = []Uplink{{"wlan0", "wifi"}}
	if p, _ := MakePlan(cfg, ownOnly); !strings.Contains(p.Summary(), "internet olmayacaq") {
		t.Error("missing no-uplink warning")
	}
	noAP := env
	noAP.Cap.AP = false
	if _, err := MakePlan(cfg, noAP); err == nil || !strings.Contains(err.Error(), "dəstəkləmir") {
		t.Fatalf("no AP: %v", err)
	}
	noHelper := env
	noHelper.HelperReady = false
	if _, err := MakePlan(cfg, noHelper); err == nil {
		t.Error("without the helper the client limit can't be enforced")
	}
}

// fake answers like nmcli/iw and records every call.
type fake struct {
	t        *testing.T
	calls    []string
	stdin    []string
	profiles []string
	devices  []string          // wireless interfaces; the n-th is on phyN
	states   map[string]string // device -> "STATE\nCONNECTION"
	active   map[string]string // device -> UUID
	failUp   bool
	// stationSSID makes `iw dev` report that wlan0 is associated on channel 1.
	stationSSID string
	onAdd       func()
}

func newFake(t *testing.T, states map[string]string, devices ...string) *fake {
	f := &fake{t: t, devices: devices, states: states, profiles: []string{"user-profile"}, active: map[string]string{}}
	for d, s := range states {
		if strings.HasPrefix(s, "100") {
			f.active[d] = "user-profile"
		}
	}
	return f
}

const free, home = "30 (disconnected)\n\n", "100 (connected)\nHome\n"

func (f *fake) Run(stdin, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if stdin != "" {
		f.stdin = append(f.stdin, stdin)
	}
	switch {
	case line == "iw dev":
		out := ""
		for i, d := range f.devices {
			out += fmt.Sprintf("phy#%d\n\tInterface %s\n\t\ttype managed\n", i, d)
			if d == "wlan0" && f.stationSSID != "" {
				out += "\t\tssid " + f.stationSSID + "\n\t\tchannel 1 (2412 MHz), width: 20 MHz\n"
			}
		}
		return out, nil
	case name == "iw" && args[len(args)-1] == "info" && args[0] == "dev":
		return "type AP\n", nil
	case strings.HasPrefix(line, "iw phy"):
		return ax201(f.t), nil
	case name == "journalctl":
		return "<info> fine\n<error> device busy s3cret-pass\n", nil
	case strings.HasPrefix(line, "ip -4"):
		return "default via 10.0.0.1 dev enp4s0\n", nil
	case strings.HasPrefix(line, "nmcli -g GENERAL.TYPE"):
		return "ethernet\n", nil
	case strings.HasPrefix(line, "nmcli -g GENERAL.STATE"):
		return f.states[args[len(args)-1]], nil
	case line == "nmcli -t -f RUNNING general":
		return "running\n", nil
	case line == "nmcli radio wifi":
		return "enabled\n", nil
	case strings.Contains(line, "show --active"):
		out := ""
		for d, u := range f.active {
			out += u + ":" + d + ":activated\n"
		}
		return out, nil
	case line == "nmcli -t -f UUID connection show":
		return strings.Join(f.profiles, "\n"), nil
	case strings.HasPrefix(line, "nmcli connection add"):
		f.profiles = append(f.profiles, args[slices.Index(args, "connection.uuid")+1])
		if f.onAdd != nil {
			f.onAdd()
		}
	case strings.Contains(line, "connection up uuid"):
		if f.failUp {
			return "", &system.Error{Name: "nmcli", Code: 4, Output: "supplicant failed"}
		}
		f.active[args[slices.Index(args, "ifname")+1]] = args[slices.Index(args, "uuid")+1]
	case strings.HasPrefix(line, "nmcli connection delete"):
		uuid := args[len(args)-1]
		f.profiles = slices.DeleteFunc(f.profiles, func(p string) bool { return p == uuid })
		for d, u := range f.active {
			if u == uuid {
				delete(f.active, d)
			}
		}
	}
	return "", nil
}

// untouched fails if anything could have disturbed the user's connections.
func (f *fake) untouched() {
	f.t.Helper()
	for _, c := range f.calls {
		for _, bad := range []string{"disconnect", "connection down", "up uuid user-profile", "delete uuid user-profile", "radio wifi off", "device set"} {
			if strings.Contains(c, bad) {
				f.t.Fatal("disturbed a connection:", c)
			}
		}
	}
	if !slices.Contains(f.profiles, "user-profile") {
		f.t.Fatal("user profile gone")
	}
}

func (f *fake) ran(part string) bool {
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.Contains(c, part) })
}

func manager(t *testing.T, f *fake) *Manager {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "helper"), nil, 0o755)
	return &Manager{Run: f, StateDir: d, Helper: filepath.Join(d, "helper"), HelperState: filepath.Join(d, "none.json"),
		UFWConf: filepath.Join(d, "ufw.conf"), Sleep: func(time.Duration) {}}
}

var testConfig = Config{SSID: "Test", Password: "s3cret-pass", Share: true, Band: "auto"}

func TestRefusesToCutAConnection(t *testing.T) {
	for name, state := range map[string]string{"connected": home, "connecting": "50 (connecting)\nHome\n"} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, map[string]string{"wlan0": state}, "wlan0")
			m := manager(t, f)
			for _, iface := range []string{"", "wlan0"} {
				cfg := testConfig
				cfg.Interface = iface
				if err := m.Start(cfg); !errors.Is(err, ErrWouldDisconnect) {
					t.Fatalf("%v", err)
				}
			}
			if f.ran("connection add") || f.ran("connection up") || f.ran("pkexec") {
				t.Fatal("changed something", f.calls)
			}
			f.untouched()
		})
	}
}

func TestSecondAdapterKeepsWiFi(t *testing.T) {
	f := newFake(t, map[string]string{"wlan0": home, "wlan1": free}, "wlan0", "wlan1")
	m := manager(t, f)
	p, err := m.Preview(testConfig)
	if err != nil || p.Interface != "wlan1" || !strings.Contains(p.Summary(), "wlan0: Home") {
		t.Fatalf("%+v %v", p, err)
	}
	if f.ran("connection add") {
		t.Fatal("preview changed something")
	}
	if err := m.Start(testConfig); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if f.active["wlan0"] != "user-profile" {
		t.Fatal("Wi-Fi lost")
	}
	f.untouched()
}

func TestAbortsIfRadioConnectsDuringStart(t *testing.T) {
	f := newFake(t, map[string]string{"wlan0": free}, "wlan0")
	f.onAdd = func() { f.states["wlan0"] = home }
	m := manager(t, f)
	if err := m.Start(testConfig); !errors.Is(err, ErrWouldDisconnect) {
		t.Fatalf("%v", err)
	}
	if f.ran("connection up") || len(f.profiles) != 1 {
		t.Fatal("activated or left a profile", f.calls)
	}
	f.untouched()
}

func TestStartStop(t *testing.T) {
	f := newFake(t, map[string]string{"wlan0": free}, "wlan0")
	m := manager(t, f)
	if err := m.Start(testConfig); err != nil {
		t.Fatal(err)
	}
	if f.ran(testConfig.Password) {
		t.Fatal("password appeared in argv")
	}
	if len(f.stdin) != 1 || !strings.Contains(f.stdin[0], testConfig.Password) {
		t.Fatal("password not passed on stdin")
	}
	if st, err := m.Status(); err != nil || !st.Active {
		t.Fatalf("%+v %v", st, err)
	}
	if m.Start(testConfig) == nil {
		t.Fatal("double start allowed")
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if st, _ := m.Status(); st.Active || st.Stale || len(f.profiles) != 1 {
		t.Fatalf("%+v %v", st, f.profiles)
	}
	f.untouched()
}

func TestStartFailureRollsBack(t *testing.T) {
	f := newFake(t, map[string]string{"wlan0": free}, "wlan0")
	f.failUp = true
	m := manager(t, f)
	err := m.Start(testConfig)
	if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "device busy ***") {
		t.Fatalf("want the redacted log reason, got %v", err)
	}
	if _, ok, _ := m.loadState(); ok || len(f.profiles) != 1 {
		t.Fatal("leftovers", f.profiles)
	}
	f.untouched()
}

func TestConcurrentStartStop(t *testing.T) {
	f := newFake(t, map[string]string{"wlan0": home}, "wlan0")
	f.stationSSID = "Home"
	m := manager(t, f)
	m.APState = filepath.Join(m.StateDir, "apsta.json")

	if err := m.Start(testConfig); !errors.Is(err, ErrNeedsConsent) {
		t.Fatal("started without consent:", err)
	}
	if f.ran("pkexec") || f.ran("connection add") {
		t.Fatal(f.calls)
	}
	if err := m.StartConcurrent(testConfig, 90); err != nil {
		t.Fatal(err)
	}
	if f.ran(testConfig.Password) || len(f.stdin) != 1 || !strings.Contains(f.stdin[0], `"max_seconds":90`) || !strings.Contains(f.stdin[0], `"station":"wlan0"`) {
		t.Fatal(f.stdin)
	}
	os.WriteFile(m.APState, []byte(`{"ssid":"Test","share":true,"ready":true}`), 0o644)
	st, err := m.Status()
	if err != nil || !st.Active || !st.State.Concurrent {
		t.Fatalf("%+v %v", st, err)
	}
	if m.Start(testConfig) == nil || m.StartConcurrent(testConfig, 0) == nil {
		t.Fatal("second start allowed")
	}
	if err := m.Stop(); err != nil || !f.ran("ap-stop") {
		t.Fatal(err, f.calls)
	}
	f.untouched()
}
