// Package probe answers one open question and nothing else: while the station
// interface stays connected, can a second AP-type interface be brought up on
// the same radio? It runs no hostapd, DHCP, NAT or firewall command.
//
// Everything it creates is volatile (under /run) and removed before it returns.
// It never changes the station interface.
package probe

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"hotspothc/internal/hotspot"
	"hotspothc/internal/system"
)

const (
	// Iface is the only interface the probe creates or deletes.
	Iface    = "hcap0"
	confName = "90-hotspothc-probe.conf"
	confBody = "[keyfile]\nunmanaged-devices+=interface-name:" + Iface + "\n"
)

var ifaceRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]{0,14}$`)

// Link is the station's association, compared before and after every change.
type Link struct {
	BSSID, SSID string
	Freq        int // MHz
	// Carrier is the kernel's carrier_changes counter: it also moves when the
	// link drops and comes back between two checks.
	Carrier string
}

// ParseLink parses `iw dev X link`. The command exits 0 when disconnected, and
// iw versions differ in printing "2412" or "2412.0".
func ParseLink(out string) (Link, bool) {
	var l Link
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "Connected to "); ok {
			l.BSSID, _, _ = strings.Cut(rest, " ")
		} else if rest, ok := strings.CutPrefix(line, "SSID: "); ok {
			l.SSID = rest
		} else if rest, ok := strings.CutPrefix(line, "freq: "); ok {
			f, _ := strconv.ParseFloat(rest, 64)
			l.Freq = int(f)
		}
	}
	return l, l.BSSID != "" && l.Freq > 0
}

// Plan is the result of the read-only preflight.
type Plan struct {
	Station, Phy, MAC string
	Link              Link
}

// String describes what Execute would do.
func (p Plan) String() string {
	return fmt.Sprintf("Bağlantı: %q, %d MHz (%s).\n"+
		"1. /run/NetworkManager/conf.d/%s yazılacaq və NetworkManager konfiqurasiyası yenidən oxunacaq.\n"+
		"2. %s radiosunda %s (AP tipi, MAC %s) yaradılacaq.\n"+
		"3. NetworkManager onu \"unmanaged\" göstərsə, ayağa qaldırılacaq.\n"+
		"4. Hər şey silinəcək. hostapd, DHCP, NAT və firewall işlədilmir.",
		p.Link.SSID, p.Link.Freq, p.Station, confName, p.Phy, Iface, p.MAC)
}

// Probe holds its dependencies so tests can fake the system.
type Probe struct {
	Run                 system.Runner
	SysNet, ConfDir     string
	IW, IP, NMCLI, NMBn string
	Sleep               func(time.Duration)
}

// New uses absolute tool paths.
func New(run system.Runner) *Probe {
	return &Probe{Run: run, SysNet: "/sys/class/net", ConfDir: "/run/NetworkManager/conf.d",
		IW: "/usr/bin/iw", IP: "/usr/bin/ip", NMCLI: "/usr/bin/nmcli", NMBn: "/usr/bin/NetworkManager",
		Sleep: time.Sleep}
}

func (p *Probe) run(name string, args ...string) (string, error) { return p.Run.Run("", name, args...) }

// Station reads the station's association and carrier counter.
func (p *Probe) Station(station string) (Link, bool) {
	out, err := p.run(p.IW, "dev", station, "link")
	if err != nil {
		return Link{}, false
	}
	l, ok := ParseLink(out)
	l.Carrier = p.read(p.SysNet, station, "carrier_changes")
	return l, ok
}

func (p *Probe) read(parts ...string) string {
	data, _ := os.ReadFile(filepath.Join(parts...))
	return strings.TrimSpace(string(data))
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist) // unknown counts as present
}

// freeMAC derives a locally administered address that no interface uses.
func (p *Probe) freeMAC(base string) (string, error) {
	hw, err := net.ParseMAC(base)
	if err != nil || len(hw) != 6 {
		return "", fmt.Errorf("MAC oxunmadı: %q", base)
	}
	used := map[string]bool{}
	entries, err := os.ReadDir(p.SysNet)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		used[strings.ToLower(p.read(p.SysNet, e.Name(), "address"))] = true
	}
	for _, bit := range []byte{0x00, 0x04, 0x08, 0x10} {
		c := slices.Clone(hw)
		c[0] = (c[0]|0x02)&^0x01 ^ bit
		if s := c.String(); !used[s] {
			return s, nil
		}
	}
	return "", errors.New("boş MAC ünvanı tapılmadı")
}

// Preflight only reads. It works without root.
func (p *Probe) Preflight(station string) (Plan, error) {
	plan := Plan{Station: station}
	if !ifaceRe.MatchString(station) || station == Iface || !exists(filepath.Join(p.SysNet, station, "phy80211")) {
		return plan, fmt.Errorf("%q Wi-Fi interfeysi deyil", station)
	}
	plan.Phy = p.read(p.SysNet, station, "phy80211", "name")
	if !ifaceRe.MatchString(plan.Phy) {
		return plan, errors.New("radio (phy) adı oxunmadı")
	}
	link, ok := p.Station(station)
	if !ok {
		return plan, fmt.Errorf("%s heç bir şəbəkəyə qoşulu deyil; sınaq mövcud bağlantı üçündür", station)
	}
	plan.Link = link
	info, err := p.run(p.IW, "phy", plan.Phy, "info")
	if err != nil {
		return plan, err
	}
	c := hotspot.ParseCapability(info)
	if !c.Concurrent {
		return plan, errors.New("kart AP + Station rejimini elan etmir")
	}
	if !slices.Contains(c.APFreqs, link.Freq) {
		return plan, fmt.Errorf("%d MHz kanalında AP açmağa icazə yoxdur (DFS, no IR və ya 6 GHz)", link.Freq)
	}
	if out, err := p.run(p.NMCLI, "-t", "-f", "RUNNING", "general"); err != nil || strings.TrimSpace(out) != "running" {
		return plan, errors.New("NetworkManager işləmir")
	}
	if exists(filepath.Join(p.SysNet, Iface)) {
		return plan, fmt.Errorf("%s artıq mövcuddur; bu icra onu yaratmayıb, toxunulmur (yarımçıq sınaqdan qalıbsa, reboot silir)", Iface)
	}
	if exists(filepath.Join(p.ConfDir, confName)) {
		return plan, fmt.Errorf("%s artıq mövcuddur; üzərinə yazılmır (yarımçıq sınaqdan qalıbsa, reboot silir)", filepath.Join(p.ConfDir, confName))
	}
	entries, err := os.ReadDir(p.SysNet)
	if err != nil {
		return plan, err
	}
	for _, e := range entries {
		if e.Name() != station && p.read(p.SysNet, e.Name(), "phy80211", "name") == plan.Phy {
			return plan, fmt.Errorf("eyni radioda başqa interfeys var (%s); nəticə yanlış olar, sınaq edilmir", e.Name())
		}
	}
	plan.MAC, err = p.freeMAC(p.read(p.SysNet, station, "address"))
	return plan, err
}

// made records what this run created, precisely enough not to remove a
// replacement that someone else put under the same name.
type made struct {
	dir     bool
	conf    os.FileInfo // identity of the file we created
	iface   bool
	ifindex string
	unsure  bool // an interface appeared that may not be ours
}

func ifaceType(info string) string {
	for _, line := range strings.Split(info, "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "type "); ok {
			return t
		}
	}
	return "naməlum"
}

// nmState is NetworkManager's state for Iface, "" while it isn't listed.
func (p *Probe) nmState() (string, error) {
	out, err := p.run(p.NMCLI, "-t", "-f", "DEVICE,STATE", "device", "status")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if state, ok := strings.CutPrefix(line, Iface+":"); ok {
			return state, nil
		}
	}
	return "", nil
}

// waitUnmanaged requires "unmanaged" to hold. A new device reports it briefly
// even when NetworkManager is about to take it over.
// WaitUnmanaged waits until NetworkManager steadily leaves Iface alone.
func (p *Probe) WaitUnmanaged() error {
	stable := 0
	for range 20 {
		state, err := p.nmState()
		if err != nil {
			return err
		}
		switch state {
		case "unmanaged":
			stable++
		case "":
			stable = 0
		default:
			return fmt.Errorf("NetworkManager %s interfeysini idarə edir (%s); qaldırılmadı", Iface, state)
		}
		if stable == 6 { // about 3 seconds
			return nil
		}
		p.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("NetworkManager %s interfeysini sabit \"unmanaged\" göstərmir; qaldırılmadı", Iface)
}

// Execute runs the probe. The report is meaningful even when err is not nil.
// A failure to bring the interface up is a finding, not an error.
func (p *Probe) Execute(station string) (report []string, err error) {
	say := func(format string, args ...any) { report = append(report, fmt.Sprintf(format, args...)) }
	plan, err := p.Preflight(station)
	if err != nil {
		return nil, err
	}
	say("Əvvəl: %q, %d MHz, BSSID %s", plan.Link.SSID, plan.Link.Freq, plan.Link.BSSID)

	var m made
	defer func() {
		rerr := p.rollback(m)
		if m.conf != nil || m.iface {
			p.Sleep(3 * time.Second) // let a delayed effect of the reload show
		}
		if rerr != nil {
			err = errors.Join(err, fmt.Errorf("ROLLBACK TAMAMLANMADI: %w (reboot bütün sınaq izlərini silir)", rerr))
		} else {
			say("Rollback tamamlandı.")
		}
		if now, ok := p.Station(station); ok && now == plan.Link {
			say("Sonda: bağlantı əvvəlki kimidir.")
		} else {
			err = errors.Join(err, fmt.Errorf("sonda %s bağlantısı əvvəlki kimi deyil; tətbiq onu dəyişmir, vəziyyəti özünüz yoxlayın", station))
		}
	}()
	same := func(after string) error {
		if now, ok := p.Station(station); !ok || now != plan.Link {
			return fmt.Errorf("%s: %s bağlantısı dəyişdi, sınaq dayandırıldı", after, station)
		}
		return nil
	}

	if !exists(p.ConfDir) {
		if err := os.Mkdir(p.ConfDir, 0o755); err != nil {
			return report, err
		}
		m.dir = true
	}
	f, err := os.OpenFile(filepath.Join(p.ConfDir, confName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return report, err
	}
	if m.conf, err = f.Stat(); err != nil {
		f.Close()
		return report, err
	}
	_, werr := f.WriteString(confBody)
	if err := errors.Join(werr, f.Chmod(0o644), f.Close()); err != nil {
		return report, err
	}
	if _, err := p.run(p.NMCLI, "general", "reload", "conf"); err != nil {
		return report, err
	}
	cfg, err := p.run(p.NMBn, "--print-config")
	if err != nil || !slices.ContainsFunc(strings.Split(cfg, "\n"), func(l string) bool {
		return strings.HasPrefix(l, "unmanaged-devices=") && strings.Contains(l, "interface-name:"+Iface)
	}) {
		return report, errors.Join(errors.New("NetworkManager \"unmanaged\" qaydasını qəbul etmədi"), err)
	}
	if err := same("konfiqurasiyadan sonra"); err != nil {
		return report, err
	}

	_, adderr := p.run(p.IW, "phy", plan.Phy, "interface", "add", Iface, "type", "__ap", "addr", plan.MAC)
	sys := filepath.Join(p.SysNet, Iface)
	if adderr != nil {
		// A command can fail (e.g. time out) after the kernel did the work.
		if exists(sys) {
			if strings.EqualFold(p.read(sys, "address"), plan.MAC) {
				m.iface, m.ifindex = true, p.read(sys, "ifindex")
			} else {
				m.unsure = true
			}
		}
		say("NƏTİCƏ: interfeys yaradılmadı: %v", adderr)
		return report, nil
	}
	m.iface, m.ifindex = true, p.read(sys, "ifindex")
	say("%s yaradıldı.", Iface)

	info, err := p.run(p.IW, "dev", Iface, "info")
	if err != nil || ifaceType(info) != "AP" {
		return report, errors.Join(fmt.Errorf("%s AP tipində deyil", Iface), err)
	}
	if !strings.Contains(strings.ToLower(info), "addr "+plan.MAC) {
		// The driver ignored the address; set it while the link is still down.
		if _, err := p.run(p.IP, "link", "set", "dev", Iface, "address", plan.MAC); err != nil {
			return report, err
		}
		if info, err = p.run(p.IW, "dev", Iface, "info"); err != nil || !strings.Contains(strings.ToLower(info), "addr "+plan.MAC) {
			return report, errors.Join(errors.New("MAC ünvanı tətbiq olunmadı"), err)
		}
	}

	if err := p.WaitUnmanaged(); err != nil {
		return report, err
	}
	if err := same("interfeys yaradıldıqdan sonra"); err != nil {
		return report, err
	}

	_, uperr := p.run(p.IP, "link", "set", "dev", Iface, "up")
	after, _ := p.run(p.IW, "dev", Iface, "info")
	kind := ifaceType(after)
	if uperr != nil {
		say("NƏTİCƏ: %s ayağa qalxmadı (tip %s): %v", Iface, kind, uperr)
	} else {
		p.Sleep(3 * time.Second)
		say("NƏTİCƏ: %s ayağa qalxdı (tip %s). Bu, hostapd-nin işləyəcəyini göstərmir.", Iface, kind)
	}
	if state, err := p.nmState(); err != nil || state != "unmanaged" {
		return report, errors.Join(fmt.Errorf("%s qaldırıldıqdan sonra \"unmanaged\" deyil (%s)", Iface, state), err)
	}
	return report, same("qaldırdıqdan sonra")
}

// rollback removes only what this run made. The interface goes first: while it
// exists the config file must stay, or NetworkManager would take it over.
func (p *Probe) rollback(m made) error {
	sys := filepath.Join(p.SysNet, Iface)
	if m.unsure {
		return fmt.Errorf("%s adlı naməlum interfeys yarandı; silinmədi, konfiqurasiya faylı saxlanıldı", Iface)
	}
	if m.iface && exists(sys) {
		if p.read(sys, "ifindex") != m.ifindex {
			return fmt.Errorf("%s başqa interfeyslə əvəz olunub; silinmədi, konfiqurasiya faylı saxlanıldı", Iface)
		}
		_, err := p.run(p.IW, "dev", Iface, "del")
		if exists(sys) {
			return errors.Join(fmt.Errorf("%s silinmədi, konfiqurasiya faylı saxlanıldı", Iface), err)
		}
	}
	path := filepath.Join(p.ConfDir, confName)
	var replaced error
	if m.conf != nil {
		now, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		case !os.SameFile(m.conf, now):
			replaced = fmt.Errorf("%s başqa faylla əvəz olunub; silinmədi", path)
		default:
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	if m.dir {
		os.Remove(p.ConfDir) // fails, harmlessly, if someone else added a file
	}
	if m.conf != nil {
		if _, err := p.run(p.NMCLI, "general", "reload", "conf"); err != nil {
			return errors.Join(replaced, err)
		}
	}
	return replaced
}
