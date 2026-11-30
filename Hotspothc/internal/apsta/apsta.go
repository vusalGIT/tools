// Package apsta runs a hotspot on a second, virtual interface of the radio
// that carries the user's Wi-Fi connection. It runs as root.
//
// Rules it keeps:
//   - the station interface is only ever read;
//   - every resource is recorded before it is created, and removal checks that
//     it is still ours;
//   - if the station connection is lost or moves, the hotspot is removed so the
//     connection can recover.
package apsta

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"hotspothc/internal/devices"
	"hotspothc/internal/helper"
	"hotspothc/internal/hotspot"
	"hotspothc/internal/probe"
	"hotspothc/internal/system"
)

// Iface is the access point interface.
const Iface = probe.Iface

const (
	confName     = "90-hotspothc-ap.conf"
	hostapdUnit  = "hotspothc-hostapd.service"
	dnsmasqUnit  = "hotspothc-dnsmasq.service"
	watchUnit    = "hotspothc-watch.service"
	natTable     = "ip hotspothc_ap"
	blockTable   = "inet hotspothc_ap_block"
	ufwComment   = "hotspothc"
	runtimeFiles = "hostapd.conf dnsmasq.conf leases"
)

// Request is what the unprivileged app asks for (JSON on stdin).
type Request struct {
	Station    string `json:"station"`
	SSID       string `json:"ssid"`
	Password   string `json:"password"`
	Hidden     bool   `json:"hidden"`
	Share      bool   `json:"share"`
	MaxSeconds int    `json:"max_seconds"` // 0: until stopped
}

// Record lists what exists on behalf of the hotspot. World-readable, no secrets.
type Record struct {
	Token    string     `json:"token"`
	Boot     string     `json:"boot"`
	Station  string     `json:"station"`
	LinkSSID string     `json:"link_ssid"`
	LinkFreq int        `json:"link_freq"`
	SSID     string     `json:"ssid"`
	Share    bool       `json:"share"`
	MAC      string     `json:"mac"`
	Subnet   string     `json:"subnet"`
	Deadline int64      `json:"deadline,omitempty"`
	MadeDir  bool       `json:"made_dir,omitempty"`
	NMConf   bool       `json:"nm_conf,omitempty"`
	Iface    bool       `json:"iface,omitempty"`
	Units    []string   `json:"units,omitempty"`
	Forward  string     `json:"forward,omitempty"` // previous ip_forward, if changed
	Tables   []string   `json:"tables,omitempty"`
	UFW      [][]string `json:"ufw,omitempty"`
	Ready    bool       `json:"ready"`
	Group    int        `json:"group"` // may read the traffic history
}

// System holds paths and tools so tests can fake the machine.
type System struct {
	Run                                           system.Runner
	SysNet, ConfDir, RunDir, StateDir             string
	ForwardPath, BootPath, UFWConf, ReasonPath    string
	IW, IP, NMCLI, NMBin, Hostapd, HostapdCLI     string
	Dnsmasq, SystemdRun, Systemctl, NFT, UFW, Log string
	Self                                          string // helper binary, for the watcher unit
	Group                                         int    // group of the user who asked
	Sleep                                         func(time.Duration)
	Now                                           func() time.Time
}

// New returns the real system with absolute tool paths.
func New(self string) *System {
	return &System{
		Run:    system.Exec{Env: []string{"PATH=/usr/bin"}, Timeout: 30 * time.Second},
		SysNet: "/sys/class/net", ConfDir: "/run/NetworkManager/conf.d",
		RunDir: "/run/hotspothc-ap", StateDir: "/var/lib/hotspothc",
		ForwardPath: "/proc/sys/net/ipv4/ip_forward", BootPath: "/proc/sys/kernel/random/boot_id",
		UFWConf: "/etc/ufw/ufw.conf", ReasonPath: "/run/hotspothc-ap.reason",
		IW: "/usr/bin/iw", IP: "/usr/bin/ip", NMCLI: "/usr/bin/nmcli", NMBin: "/usr/bin/NetworkManager",
		Hostapd: "/usr/bin/hostapd", HostapdCLI: "/usr/bin/hostapd_cli", Dnsmasq: "/usr/bin/dnsmasq",
		SystemdRun: "/usr/bin/systemd-run", Systemctl: "/usr/bin/systemctl",
		NFT: "/usr/bin/nft", UFW: "/usr/bin/ufw", Log: "/usr/bin/journalctl",
		Self: self, Sleep: time.Sleep, Now: time.Now,
	}
}

func (s *System) run(name string, args ...string) (string, error) {
	return s.Run.Run("", name, args...)
}

func (s *System) probe() *probe.Probe {
	return &probe.Probe{Run: s.Run, SysNet: s.SysNet, ConfDir: s.ConfDir,
		IW: s.IW, IP: s.IP, NMCLI: s.NMCLI, NMBn: s.NMBin, Sleep: s.Sleep}
}

func (s *System) recordPath() string { return filepath.Join(s.StateDir, "apsta.json") }

// Load returns the record, or nil when no hotspot is recorded.
func (s *System) Load() (*Record, error) {
	data, err := os.ReadFile(s.recordPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	r := &Record{}
	if err == nil {
		err = json.Unmarshal(data, r)
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", s.recordPath(), err)
	}
	return r, nil
}

func (s *System) save(r *Record) error {
	data, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.StateDir, 0o755); err != nil {
		return err
	}
	tmp := s.recordPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.recordPath())
}

func (s *System) read(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func (s *System) unitLoaded(unit string) bool {
	out, err := s.run(s.Systemctl, "show", "-p", "LoadState", "--value", unit)
	return err != nil || strings.TrimSpace(out) != "not-found" // unknown counts as present
}

func (s *System) unitActive(unit string) bool {
	_, err := s.run(s.Systemctl, "is-active", "--quiet", unit)
	return err == nil
}

func (s *System) tableExists(table string) bool {
	_, err := s.run(s.NFT, append([]string{"list", "table"}, strings.Fields(table)...)...)
	return err == nil
}

var prefixRe = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}/\d{1,2}\b`)

// pickSubnet returns a /24 that overlaps no existing route or address.
func pickSubnet(routes string) (netip.Prefix, error) {
	var used []netip.Prefix
	for _, m := range prefixRe.FindAllString(routes, -1) {
		if p, err := netip.ParsePrefix(m); err == nil && p.Bits() > 0 {
			used = append(used, p.Masked())
		}
	}
	for _, c := range []string{"10.42.42.0/24", "192.168.42.0/24", "172.30.42.0/24", "192.168.199.0/24", "10.211.73.0/24"} {
		p := netip.MustParsePrefix(c)
		if !slices.ContainsFunc(used, p.Overlaps) {
			return p, nil
		}
	}
	return netip.Prefix{}, errors.New("boş alt şəbəkə tapılmadı")
}

func host(p netip.Prefix, n byte) string {
	a := p.Addr().As4()
	a[3] = n
	return netip.AddrFrom4(a).String()
}

func hostapdConf(req Request, freq int, country, ctrl string) string {
	band, channel := hotspot.ChannelOf(freq)
	mode := "g"
	if band == "a" {
		mode = "a"
	}
	hidden := 0
	if req.Hidden {
		hidden = 1
	}
	lines := []string{
		"interface=" + Iface, "driver=nl80211", "ctrl_interface=" + ctrl, "ctrl_interface_group=0",
		fmt.Sprintf("ssid2=%x", req.SSID), "utf8_ssid=1", // hex: no escaping pitfalls
		"hw_mode=" + mode, fmt.Sprintf("channel=%d", channel), "ieee80211n=1", "wmm_enabled=1",
		"auth_algs=1", fmt.Sprintf("ignore_broadcast_ssid=%d", hidden),
		// The access point itself refuses a ninth device; a vanished one is
		// dropped after two idle minutes, freeing its place.
		fmt.Sprintf("max_num_sta=%d", devices.MaxClients), "ap_max_inactivity=120",
		"wpa=2", "wpa_key_mgmt=WPA-PSK", "rsn_pairwise=CCMP", "wpa_passphrase=" + req.Password,
	}
	if band == "a" {
		lines = append(lines, "ieee80211ac=1")
		if country != "" {
			lines = append(lines, "country_code="+country, "ieee80211d=1")
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func dnsmasqConf(subnet netip.Prefix, leases string, share bool) string {
	gw := host(subnet, 1)
	lines := []string{
		"interface=" + Iface, "bind-interfaces", "except-interface=lo", "listen-address=" + gw,
		fmt.Sprintf("dhcp-range=%s,%s,255.255.255.0,12h", host(subnet, 10), host(subnet, 200)),
		"dhcp-leasefile=" + leases, "dhcp-authoritative",
	}
	if share {
		lines = append(lines, "dhcp-option=option:router,"+gw, "dhcp-option=option:dns-server,"+gw, "domain-needed", "bogus-priv")
	} else {
		lines = append(lines, "port=0", "dhcp-option=3", "dhcp-option=6") // no gateway, no DNS
	}
	return strings.Join(lines, "\n") + "\n"
}

var countryRe = regexp.MustCompile(`country ([A-Z]{2}):`)

func (s *System) country() string {
	out, _ := s.run(s.IW, "reg", "get")
	if i := strings.Index(out, "(self-managed)"); i >= 0 {
		out = out[i:]
	}
	if m := countryRe.FindStringSubmatch(out); m != nil && m[1] != "00" {
		return m[1]
	}
	return ""
}

// preflight only reads.
func (s *System) preflight(station string) (probe.Plan, netip.Prefix, error) {
	var none netip.Prefix
	if r, err := s.Load(); err != nil {
		return probe.Plan{}, none, err
	} else if r != nil {
		return probe.Plan{}, none, errors.New("əvvəlki hotspot qeydi var; əvvəlcə təmizləyin")
	}
	plan, err := s.probe().Preflight(station)
	if err != nil {
		return plan, none, err
	}
	for _, tool := range []string{s.Hostapd, s.HostapdCLI, s.Dnsmasq, s.NFT, s.SystemdRun} {
		if !exists(tool) {
			return plan, none, fmt.Errorf("%s quraşdırılmayıb", tool)
		}
	}
	for _, unit := range []string{hostapdUnit, dnsmasqUnit, watchUnit} {
		if s.unitLoaded(unit) {
			return plan, none, fmt.Errorf("%s artıq mövcuddur; toxunulmur", unit)
		}
	}
	for _, t := range []string{natTable, blockTable} {
		if s.tableExists(t) {
			return plan, none, fmt.Errorf("nft cədvəli %q artıq mövcuddur; toxunulmur", t)
		}
	}
	if exists(filepath.Join(s.ConfDir, confName)) {
		return plan, none, fmt.Errorf("%s artıq mövcuddur", confName)
	}
	routes, err := s.run(s.IP, "-4", "route", "show", "table", "all")
	if err != nil {
		return plan, none, err
	}
	subnet, err := pickSubnet(routes)
	return plan, subnet, err
}

// Start brings the hotspot up. Any failure removes everything again.
func (s *System) Start(req Request) (err error) {
	if err := (hotspot.Config{SSID: req.SSID, Password: req.Password}).Validate(); err != nil {
		return err
	}
	plan, subnet, err := s.preflight(req.Station)
	if err != nil {
		return err
	}
	token := make([]byte, 16)
	rand.Read(token)
	r := &Record{Token: fmt.Sprintf("%x", token), Boot: s.read(s.BootPath), Station: req.Station,
		LinkSSID: plan.Link.SSID, LinkFreq: plan.Link.Freq, SSID: req.SSID, Share: req.Share,
		MAC: plan.MAC, Subnet: subnet.String(), Group: s.Group}
	if req.MaxSeconds > 0 {
		r.Deadline = s.Now().Add(time.Duration(req.MaxSeconds) * time.Second).Unix()
	}
	os.Remove(s.ReasonPath)
	if err := s.save(r); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if derr := s.Down(false); derr != nil {
				err = errors.Join(err, fmt.Errorf("təmizləmə tamamlanmadı: %w", derr))
			}
		}
	}()
	// The station must be exactly as before after every step.
	same := func(after string) error {
		if now, ok := s.probe().Station(req.Station); !ok || now != plan.Link {
			return fmt.Errorf("%s: %s bağlantısı dəyişdi, hotspot ləğv edildi", after, req.Station)
		}
		return nil
	}
	record := func() error { return s.save(r) }

	// 1. Tell NetworkManager to leave the name alone, before it exists.
	if !exists(s.ConfDir) {
		r.MadeDir = true
		if err := record(); err != nil {
			return err
		}
		if err := os.Mkdir(s.ConfDir, 0o755); err != nil {
			return err
		}
	}
	r.NMConf = true
	if err := record(); err != nil {
		return err
	}
	conf := "# " + r.Token + "\n[keyfile]\nunmanaged-devices+=interface-name:" + Iface + "\n"
	if err := writeNew(filepath.Join(s.ConfDir, confName), conf, 0o644); err != nil {
		return err
	}
	if _, err := s.run(s.NMCLI, "general", "reload", "conf"); err != nil {
		return err
	}
	cfg, err := s.run(s.NMBin, "--print-config")
	if err != nil || !strings.Contains(cfg, "interface-name:"+Iface) {
		return errors.Join(errors.New("NetworkManager \"unmanaged\" qaydasını qəbul etmədi"), err)
	}
	if err := same("NetworkManager konfiqurasiyasından sonra"); err != nil {
		return err
	}

	// 2. The virtual interface, with its own address from the start.
	r.Iface = true
	if err := record(); err != nil {
		return err
	}
	if _, err := s.run(s.IW, "phy", plan.Phy, "interface", "add", Iface, "type", "__ap", "addr", plan.MAC); err != nil {
		return fmt.Errorf("virtual AP interfeysi yaradılmadı: %w", err)
	}
	info, err := s.run(s.IW, "dev", Iface, "info")
	if err != nil || !strings.Contains(info+"\n", "type AP\n") {
		return errors.Join(fmt.Errorf("%s AP tipində deyil", Iface), err)
	}
	if !strings.Contains(strings.ToLower(info), plan.MAC) {
		if _, err := s.run(s.IP, "link", "set", "dev", Iface, "address", plan.MAC); err != nil {
			return err
		}
		if info, err = s.run(s.IW, "dev", Iface, "info"); err != nil || !strings.Contains(strings.ToLower(info), plan.MAC) {
			return errors.Join(errors.New("MAC ünvanı tətbiq olunmadı"), err)
		}
	}
	if err := s.probe().WaitUnmanaged(); err != nil {
		return err
	}
	if err := same("interfeys yaradıldıqdan sonra"); err != nil {
		return err
	}

	// 3. hostapd on the station's channel.
	if err := os.MkdirAll(s.RunDir, 0o755); err != nil {
		return err
	}
	ctrl := filepath.Join(s.RunDir, "ctrl")
	hconf := filepath.Join(s.RunDir, "hostapd.conf")
	os.Remove(hconf)
	if err := writeNew(hconf, hostapdConf(req, plan.Link.Freq, s.country(), ctrl), 0o600); err != nil {
		return err
	}
	if err := s.startUnit(r, hostapdUnit, s.Hostapd, hconf); err != nil {
		return err
	}
	if err := s.waitEnabled(ctrl); err != nil {
		return fmt.Errorf("%w%s", err, s.unitLog(hostapdUnit, req.Password))
	}
	if err := same("hostapd başladıqdan sonra"); err != nil {
		return err
	}

	// 4. Address and DHCP/DNS.
	if _, err := s.run(s.IP, "addr", "add", host(subnet, 1)+"/24", "dev", Iface); err != nil {
		return err
	}
	dconf := filepath.Join(s.RunDir, "dnsmasq.conf")
	os.Remove(dconf)
	if err := writeNew(dconf, dnsmasqConf(subnet, filepath.Join(s.RunDir, "leases"), req.Share), 0o644); err != nil {
		return err
	}
	// Firewall first, so the first DHCP request isn't dropped.
	if err := s.openFirewall(r, req.Share); err != nil {
		return err
	}
	if err := s.startUnit(r, dnsmasqUnit, s.Dnsmasq, "--keep-in-foreground", "--conf-file="+dconf); err != nil {
		return err
	}
	s.Sleep(time.Second)
	if !s.unitActive(dnsmasqUnit) {
		return errors.New("dnsmasq başlamadı" + s.unitLog(dnsmasqUnit, req.Password))
	}

	// 5. Routing: share, or make sure nothing is forwarded.
	table, rules := blockTable, blockRules()
	if req.Share {
		if prev := s.read(s.ForwardPath); prev != "1" {
			r.Forward = prev
			if err := record(); err != nil {
				return err
			}
			if err := os.WriteFile(s.ForwardPath, []byte("1\n"), 0o644); err != nil {
				return err
			}
		}
		table, rules = natTable, natRules(subnet)
	}
	r.Tables = append(r.Tables, table)
	if err := record(); err != nil {
		return err
	}
	if _, err := s.Run.Run(rules, s.NFT, "-f", "-"); err != nil {
		return err
	}

	// 6. Settle, verify both sides, then start the watcher.
	s.Sleep(3 * time.Second)
	if err := same("hotspot qurulduqdan sonra"); err != nil {
		return err
	}
	if info, err := s.run(s.IW, "dev", Iface, "info"); err != nil || !strings.Contains(info, "type AP") || !s.unitActive(hostapdUnit) {
		return errors.Join(errors.New("hotspot yayımda qalmadı"+s.unitLog(hostapdUnit, req.Password)), err)
	}
	r.Ready = true
	if err := record(); err != nil {
		return err
	}
	return s.startUnit(r, watchUnit, s.Self, "ap-watch")
}

// blockRules keep a local-only hotspot from forwarding anything.
func blockRules() string {
	return fmt.Sprintf("table %s {\n chain forward {\n  type filter hook forward priority -10; policy accept;\n"+
		"  iifname \"%s\" drop\n  oifname \"%s\" drop\n }\n}\n", blockTable, Iface, Iface)
}

func natRules(subnet netip.Prefix) string {
	return fmt.Sprintf("table %s {\n chain postrouting {\n  type nat hook postrouting priority srcnat; policy accept;\n"+
		"  ip saddr %s ip daddr != %s masquerade\n }\n}\n", natTable, subnet, subnet)
}

func writeNew(path, content string, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(content)
	return errors.Join(werr, f.Chmod(mode), f.Close())
}

func (s *System) startUnit(r *Record, unit string, argv ...string) error {
	r.Units = append(r.Units, unit)
	if err := s.save(r); err != nil {
		return err
	}
	args := append([]string{"--unit=" + unit, "--collect", "--quiet", "--"}, argv...)
	_, err := s.run(s.SystemdRun, args...)
	return err
}

func (s *System) waitEnabled(ctrl string) error {
	for range 20 {
		out, err := s.run(s.HostapdCLI, "-p", ctrl, "-i", Iface, "status")
		if err == nil && slices.Contains(strings.Split(out, "\n"), "state=ENABLED") {
			return nil
		}
		s.Sleep(500 * time.Millisecond)
	}
	return errors.New("hostapd yayıma başlamadı")
}

func (s *System) unitLog(unit, secret string) string {
	out, err := s.run(s.Log, "-u", unit, "-n", "8", "--no-pager", "-o", "cat")
	if err != nil || strings.TrimSpace(out) == "" {
		return ""
	}
	return "\n" + strings.ReplaceAll(strings.TrimSpace(out), secret, "***")
}

// openFirewall adds this app's UFW rules, if UFW is enabled.
func (s *System) openFirewall(r *Record, share bool) error {
	if !slices.Contains(strings.Fields(strings.ToLower(s.read(s.UFWConf))), "enabled=yes") {
		return nil
	}
	rules := [][]string{
		{"allow", "in", "on", Iface, "to", "any", "port", "67", "proto", "udp"},
		{"allow", "in", "on", Iface, "to", "any", "port", "53"},
	}
	if share {
		rules = append(rules, []string{"route", "allow", "in", "on", Iface})
	}
	for _, rule := range rules {
		r.UFW = append(r.UFW, rule) // intent first: a crash must not orphan it
		if err := s.save(r); err != nil {
			return err
		}
		out, err := s.run(s.UFW, append(slices.Clone(rule), "comment", ufwComment)...)
		if err != nil {
			return err
		}
		if !helper.Added(out) { // it already existed: it is the user's
			r.UFW = r.UFW[:len(r.UFW)-1]
			if err := s.save(r); err != nil {
				return err
			}
		}
	}
	return nil
}

// Down removes what the record lists. fromWatcher leaves the watcher's own
// unit alone. Whatever can't be removed stays recorded.
func (s *System) Down(fromWatcher bool) error {
	r, err := s.Load()
	if err != nil || r == nil {
		return err
	}
	// After a reboot only the UFW rules are still there.
	sameBoot := r.Boot == s.read(s.BootPath)
	var errs []error

	var rules [][]string
	for _, rule := range r.UFW {
		// A recorded intent may never have been added; that is not a failure.
		if _, err := s.run(s.UFW, helper.DeleteArgs(rule)...); err != nil && !strings.Contains(err.Error(), "non-existent") {
			errs, rules = append(errs, err), append(rules, rule)
		}
	}
	r.UFW = rules
	if sameBoot {
		// Last counters, while the stations are still there.
		if r.Ready && exists(filepath.Join(s.SysNet, Iface)) {
			s.sample(r, nil)
		}
		var tables []string
		for _, t := range r.Tables {
			if s.tableExists(t) {
				if _, err := s.run(s.NFT, append([]string{"delete", "table"}, strings.Fields(t)...)...); err != nil {
					errs, tables = append(errs, err), append(tables, t)
				}
			}
		}
		r.Tables = tables
		if r.Forward != "" {
			if err := os.WriteFile(s.ForwardPath, []byte(r.Forward+"\n"), 0o644); err != nil {
				errs = append(errs, err)
			} else {
				r.Forward = ""
			}
		}
		var units []string
		for _, unit := range []string{watchUnit, dnsmasqUnit, hostapdUnit} {
			if !slices.Contains(r.Units, unit) || fromWatcher && unit == watchUnit || !s.unitLoaded(unit) {
				continue
			}
			if _, err := s.run(s.Systemctl, "stop", unit); err != nil {
				errs, units = append(errs, err), append(units, unit)
			}
		}
		r.Units = units
		errs = append(errs, s.removeInterface(r))
		for _, name := range strings.Fields(runtimeFiles) {
			os.Remove(filepath.Join(s.RunDir, name))
		}
		os.Remove(filepath.Join(s.RunDir, "ctrl"))
		os.Remove(s.RunDir)
	}
	if err := errors.Join(errs...); err != nil {
		return errors.Join(err, s.save(r))
	}
	return os.Remove(s.recordPath())
}

// removeInterface deletes our interface, and only then our NetworkManager rule.
func (s *System) removeInterface(r *Record) error {
	sys := filepath.Join(s.SysNet, Iface)
	if r.Iface && exists(sys) {
		if !strings.EqualFold(s.read(filepath.Join(sys, "address")), r.MAC) {
			return fmt.Errorf("%s başqa interfeysdir (MAC fərqlidir); toxunulmur", Iface)
		}
		_, err := s.run(s.IW, "dev", Iface, "del")
		if exists(sys) {
			return errors.Join(fmt.Errorf("%s silinmədi", Iface), err)
		}
	}
	r.Iface = false
	if r.NMConf {
		path := filepath.Join(s.ConfDir, confName)
		data, err := os.ReadFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		case len(data) > 0 && !strings.HasPrefix(string(data), "# "+r.Token+"\n"):
			return fmt.Errorf("%s bu tətbiqin faylı deyil; silinmədi", path)
		default:
			if err := os.Remove(path); err != nil {
				return err
			}
		}
		if r.MadeDir {
			os.Remove(s.ConfDir) // only succeeds when empty
		}
		if _, err := s.run(s.NMCLI, "general", "reload", "conf"); err != nil {
			return err
		}
		r.NMConf = false
	}
	return nil
}

// StatsPath is the traffic history of AP+STA hotspots. It survives restarts.
func (s *System) StatsPath() string { return filepath.Join(s.StateDir, "stats.json") }

// sample adds the stations' counters to the history. The file is written when
// who is connected changed, or when ledger is nil (a final sample).
func (s *System) sample(r *Record, ledger *devices.Ledger) (changed bool) {
	final := ledger == nil
	if final {
		var err error
		if ledger, err = devices.LoadLedger(s.StatsPath()); err != nil {
			return false // never replace a history we couldn't read
		}
	}
	out, err := s.run(s.IW, "dev", Iface, "station", "dump")
	if err != nil {
		return false
	}
	before := connected(ledger)
	leases, _ := os.ReadFile(filepath.Join(s.RunDir, "leases"))
	ledger.Update(r.Token, devices.ParseStations(out), devices.ParseLeases(string(leases)))
	if final {
		devices.WriteJSON(s.StatsPath(), ledger, r.Group)
	}
	return before != connected(ledger)
}

func connected(l *devices.Ledger) string {
	var macs []string
	for mac, e := range l.Devices {
		if e.Live {
			macs = append(macs, mac)
		}
	}
	slices.Sort(macs)
	return strings.Join(macs, " ")
}

// Watch blocks until the hotspot must go, and says why. "" means it was
// already removed by someone else.
func (s *System) Watch() (reason string) {
	bad := 0
	ledger, lerr := devices.LoadLedger(s.StatsPath())
	for tick := 0; ; tick++ {
		r, err := s.Load()
		if err != nil || r == nil {
			return ""
		}
		if r.Ready && lerr == nil && (s.sample(r, ledger) || tick%5 == 0) {
			devices.WriteJSON(s.StatsPath(), ledger, r.Group)
		}
		now, ok := s.probe().Station(r.Station)
		if ok && now.SSID == r.LinkSSID && now.Freq == r.LinkFreq {
			bad = 0
		} else {
			bad++
		}
		switch {
		case bad >= 2:
			// With one channel, a running AP can stop the station from
			// reconnecting or moving, so get out of its way.
			reason = fmt.Sprintf("%s bağlantısı itdi və ya kanal dəyişdi; hotspot dayandırıldı.", r.Station)
		case !s.unitActive(hostapdUnit):
			reason = "hostapd dayandı; hotspot söndürüldü."
		case !s.unitActive(dnsmasqUnit):
			reason = "dnsmasq dayandı; hotspot söndürüldü."
		case r.Deadline != 0 && s.Now().Unix() >= r.Deadline:
			reason = "Sınaq müddəti bitdi; hotspot dayandırıldı."
		default:
			s.Sleep(2 * time.Second)
			continue
		}
		os.WriteFile(s.ReasonPath, []byte(reason+"\n"), 0o644)
		return reason
	}
}
