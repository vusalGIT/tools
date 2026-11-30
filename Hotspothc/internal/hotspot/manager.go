package hotspot

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"hotspothc/internal/system"
)

// LibDir holds the privileged programs; packages override it with -ldflags -X.
var LibDir = "/usr/local/lib/hotspothc"

// State records what a running hotspot consists of, so Stop undoes exactly that.
type State struct {
	UUID      string `json:"uuid"`
	Interface string `json:"interface"`
	SSID      string `json:"ssid"`
	Share     bool   `json:"share"`
	Helper    bool   `json:"helper"`
	// Concurrent hotspots are recorded by the root helper, not here.
	Concurrent bool   `json:"-"`
	Session    string `json:"-"` // identifies an AP+STA run
}

// Status is what the UI shows.
type Status struct {
	Active bool
	Stale  bool // recorded but no longer running
	State  State
	Reason string // why the watcher stopped an AP+STA hotspot
}

// Manager drives NetworkManager as the current user.
type Manager struct {
	Run         system.Runner
	StateDir    string
	Helper      string // installed privileged helper
	HelperState string // the helper's root-owned record
	UFWConf     string
	Log         func(string)
	Sleep       func(time.Duration)
	APState     string   // the helper's AP+STA record (world-readable)
	APReason    string   // why the watcher stopped it
	APTools     []string // programs the AP+STA mode needs
	APStats     string   // traffic history written by the root watcher
	APLeases    string   // its DHCP leases

	mu sync.Mutex
}

// New returns a Manager for the real system.
func New(log func(string)) *Manager {
	return &Manager{
		Run:         system.Exec{Timeout: 3 * time.Minute}, // pkexec waits for the password
		StateDir:    stateDir(),
		Helper:      filepath.Join(LibDir, "hotspothc-helper"),
		HelperState: "/var/lib/hotspothc/helper.json",
		UFWConf:     "/etc/ufw/ufw.conf",
		Log:         log,
		Sleep:       time.Sleep,
		APState:     "/var/lib/hotspothc/apsta.json",
		APReason:    "/run/hotspothc-ap.reason",
		APStats:     "/var/lib/hotspothc/stats.json",
		APLeases:    "/run/hotspothc-ap/leases",
		APTools:     []string{"/usr/bin/hostapd", "/usr/bin/hostapd_cli", "/usr/bin/dnsmasq", "/usr/bin/nft"},
	}
}

func stateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "hotspothc")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "hotspothc")
}

func (m *Manager) logf(format string, args ...any) {
	if m.Log != nil {
		m.Log(fmt.Sprintf(format, args...))
	}
}

// Interfaces lists wireless interfaces usable as the hotspot's radio.
func (m *Manager) Interfaces() ([]Interface, error) {
	out, err := m.Run.Run("", "iw", "dev")
	if err != nil {
		return nil, fmt.Errorf("Wi-Fi interfeysləri oxunmadı (iw quraşdırılıb?): %w", err)
	}
	return slices.DeleteFunc(ParseDev(out), func(i Interface) bool {
		return i.Type != "managed" && i.Type != "AP"
	}), nil
}

// lock stops two instances (or two clicks) from interleaving.
func (m *Manager) lock() (func(), error) {
	m.mu.Lock()
	if err := os.MkdirAll(m.StateDir, 0o700); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(m.StateDir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err != nil {
			f.Close()
			err = errors.New("Başqa bir Hotspothc əməliyyatı davam edir.")
		}
	}
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	return func() { f.Close(); m.mu.Unlock() }, nil
}

func (m *Manager) statePath() string { return filepath.Join(m.StateDir, "hotspot.json") }

func (m *Manager) loadState() (State, bool, error) {
	var s State
	data, err := os.ReadFile(m.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return s, false, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		return s, false, fmt.Errorf("vəziyyət faylı oxunmadı (%s): %w", m.statePath(), err)
	}
	return s, true, nil
}

func (m *Manager) saveState(s State) error {
	data, _ := json.MarshalIndent(s, "", "  ")
	tmp := m.statePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.statePath())
}

// activeConnections maps device -> connection UUID.
func (m *Manager) activeConnections() (map[string]string, error) {
	out, err := m.Run.Run("", "nmcli", "-t", "-f", "UUID,DEVICE,STATE", "connection", "show", "--active")
	if err != nil {
		return nil, explain(err)
	}
	active := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Split(line, ":"); len(f) == 3 && f[2] == "activated" {
			active[f[1]] = f[0]
		}
	}
	return active, nil
}

// concurrent returns the helper's record of an AP+STA hotspot.
func (m *Manager) concurrent() (state State, ready, ok bool, err error) {
	data, err := os.ReadFile(m.APState)
	if m.APState == "" || errors.Is(err, fs.ErrNotExist) {
		return state, false, false, nil
	}
	var r struct {
		SSID  string `json:"ssid"`
		Share bool   `json:"share"`
		Ready bool   `json:"ready"`
		Token string `json:"token"`
	}
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	if err != nil {
		return state, false, false, fmt.Errorf("hotspot qeydi oxunmadı (%s): %w", m.APState, err)
	}
	return State{Interface: APInterface, SSID: r.SSID, Share: r.Share, Concurrent: true, Session: r.Token}, r.Ready, true, nil
}

// Status reports the hotspot this app started, if any.
func (m *Manager) Status() (Status, error) {
	if s, ready, ok, err := m.concurrent(); err != nil {
		return Status{}, err
	} else if ok {
		info, err := m.Run.Run("", "iw", "dev", APInterface, "info")
		st := Status{State: s, Active: ready && err == nil && strings.Contains(info, "type AP")}
		st.Stale = !st.Active
		return st, nil
	}
	s, ok, err := m.loadState()
	if err != nil || !ok {
		reason, _ := os.ReadFile(m.APReason)
		return Status{Reason: strings.TrimSpace(string(reason))}, err
	}
	active, err := m.activeConnections()
	if err != nil {
		return Status{State: s}, err
	}
	st := Status{State: s, Active: active[s.Interface] == s.UUID}
	st.Stale = !st.Active
	return st, nil
}

func (m *Manager) helperReady() bool {
	info, err := os.Stat(m.Helper)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

func (m *Manager) ufwEnabled() bool {
	data, err := os.ReadFile(m.UFWConf)
	return err == nil && slices.Contains(strings.Fields(strings.ToLower(string(data))), "enabled=yes")
}

// radio is one wireless interface and what NetworkManager is doing with it.
type radio struct {
	Interface
	state      int // NetworkManager device state: 30 = disconnected (free)
	connection string
}

func (m *Manager) radios() ([]radio, error) {
	list, err := m.Interfaces()
	if err != nil {
		return nil, err
	}
	var radios []radio
	for _, i := range list {
		out, err := m.Run.Run("", "nmcli", "-g", "GENERAL.STATE,GENERAL.CONNECTION", "device", "show", i.Name)
		if err != nil {
			// Unknown state must never be treated as free.
			return nil, fmt.Errorf("%s vəziyyəti oxunmadı: %w", i.Name, explain(err))
		}
		state, connection, _ := strings.Cut(out, "\n")
		r := radio{Interface: i, connection: strings.ReplaceAll(strings.TrimSpace(connection), `\:`, ":")}
		code, _, _ := strings.Cut(state, " ")
		r.state, _ = strconv.Atoi(code)
		radios = append(radios, r)
	}
	return radios, nil
}

// inUse reports a connection, or one being set up, on the interface.
func (r radio) inUse() bool { return r.state >= 40 || r.SSID != "" || r.Type == "AP" }

func (r radio) describe() string {
	name := r.connection
	if name == "" {
		name = r.SSID
	}
	s := fmt.Sprintf("%s hazırda \"%s\" bağlantısı üçün istifadə olunur", r.Name, name)
	if _, channel := ChannelOf(r.Freq); channel != 0 {
		s += fmt.Sprintf(" (%d MHz, kanal %d)", r.Freq, channel)
	}
	return s + "."
}

// environment collects what MakePlan needs. It only reads.
func (m *Manager) environment(wanted string) (Environment, error) {
	env := Environment{HelperReady: m.helperReady(), UFW: m.ufwEnabled(), ToolsReady: true}
	for _, tool := range m.APTools {
		if _, err := os.Stat(tool); err != nil {
			env.ToolsReady = false
		}
	}
	out, err := m.Run.Run("", "nmcli", "-t", "-f", "RUNNING", "general")
	if err != nil || strings.TrimSpace(out) != "running" {
		return env, errors.New("NetworkManager işləmir. Yoxlayın: systemctl status NetworkManager")
	}
	if out, err = m.Run.Run("", "nmcli", "radio", "wifi"); err == nil && strings.TrimSpace(out) != "enabled" {
		return env, errors.New("Wi-Fi söndürülüb. Wi-Fi-ı (və ya uçuş rejimini) yoxlayın.")
	}
	radios, err := m.radios()
	if err != nil {
		return env, err
	}
	if len(radios) == 0 {
		return env, errors.New("Wi-Fi interfeysi tapılmadı. Adapter və sürücünü yoxlayın.")
	}

	busy := map[string]string{} // phy -> reason: all interfaces of a radio share it
	for _, r := range radios {
		if r.inUse() {
			busy[r.Phy] = r.describe()
			env.Kept = append(env.Kept, fmt.Sprintf("%s: %s", r.Name, r.connection))
		}
	}
	// Automatic prefers a free radio that can be an access point.
	chosen, score := -1, -1
	var capability Capability
	for i, r := range radios {
		if wanted != "" && r.Name != wanted {
			continue
		}
		info, err := m.Run.Run("", "iw", "phy", r.Phy, "info")
		if err != nil {
			return env, fmt.Errorf("kartın imkanları oxunmadı: %w", err)
		}
		c := ParseCapability(info)
		n := 0
		if c.AP {
			n += 1
			if busy[r.Phy] == "" && r.state == 30 {
				n += 2
			}
		}
		if n > score {
			chosen, score, capability = i, n, c
		}
	}
	if chosen < 0 {
		return env, fmt.Errorf("%s interfeysi tapılmadı.", wanted)
	}
	r := radios[chosen]
	env.Base, env.Cap, env.Busy = r.Interface, capability, busy[r.Phy]
	all, err := m.Run.Run("", "iw", "dev")
	if err != nil {
		return env, err
	}
	env.Alone = !slices.ContainsFunc(ParseDev(all), func(i Interface) bool { return i.Phy == r.Phy && i.Name != r.Name })
	if env.Busy == "" && r.state != 30 {
		return env, fmt.Errorf("%s hazır deyil (NetworkManager vəziyyəti %d): söndürülüb və ya idarə olunmur.", r.Name, r.state)
	}

	routes, err := m.Run.Run("", "ip", "-4", "route", "show", "default")
	if err == nil {
		for _, line := range strings.Split(routes, "\n") {
			f := strings.Fields(line)
			i := slices.Index(f, "dev")
			if i < 0 || i+1 >= len(f) || slices.ContainsFunc(env.Uplinks, func(u Uplink) bool { return u.Device == f[i+1] }) {
				continue
			}
			kind, _ := m.Run.Run("", "nmcli", "-g", "GENERAL.TYPE", "device", "show", f[i+1])
			env.Uplinks = append(env.Uplinks, Uplink{Device: f[i+1], Type: strings.TrimSpace(kind)})
		}
	}
	return env, nil
}

// Preview says what Start would do, without changing anything. An error is
// the reason Start would refuse.
func (m *Manager) Preview(cfg Config) (Plan, error) {
	env, err := m.environment(cfg.Interface)
	if err != nil {
		return Plan{}, err
	}
	return MakePlan(cfg, env)
}

// Start brings the hotspot up. On failure everything it did is undone.
func (m *Manager) Start(cfg Config) (err error) {
	if err := cfg.Validate(); err != nil {
		return err
	}
	unlock, err := m.lock()
	if err != nil {
		return err
	}
	defer unlock()

	if _, _, ok, err := m.concurrent(); err != nil {
		return err
	} else if ok {
		return errors.New("Hotspot artıq qeyddədir. Əvvəlcə dayandırın / təmizləyin.")
	}
	old, ok, err := m.loadState()
	if err != nil {
		return err
	}
	if ok {
		active, err := m.activeConnections()
		if err != nil {
			return err
		}
		if active[old.Interface] == old.UUID {
			return errors.New("Hotspot artıq işləyir. Əvvəlcə dayandırın.")
		}
		m.logf("Əvvəlki yarımçıq hotspot təmizlənir…")
		if err := m.cleanup(old); err != nil {
			return err
		}
	}

	plan, err := m.Preview(cfg)
	if err != nil {
		return err
	}
	if plan.Concurrent {
		return ErrNeedsConsent
	}
	for _, note := range plan.Notes {
		m.logf("%s", note)
	}

	s := State{UUID: newUUID(), Interface: plan.Interface, SSID: cfg.SSID, Share: cfg.Share}
	// Recorded before the first change, so even a crash can be cleaned up.
	s.Helper = plan.UseHelper
	if err := m.saveState(s); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			m.logf("Xəta oldu, dəyişikliklər geri qaytarılır…")
			if cerr := m.cleanup(s); cerr != nil {
				err = errors.Join(err, cerr)
			}
		}
	}()

	if plan.UseHelper {
		args := []string{m.Helper, "up", "--iface", plan.Interface}
		if plan.Share {
			args = append(args, "--share")
		}
		m.logf("Administrator icazəsi istənilir (firewall qaydaları)…")
		if _, err := m.Run.Run("", "pkexec", args...); err != nil {
			return explain(err)
		}
	}
	m.logf("NetworkManager profili yaradılır (%s)…", plan.Interface)
	if _, err := m.Run.Run("", "nmcli", addArgs(cfg, plan, s.UUID)...); err != nil {
		return explain(err)
	}
	// The password prompt and profile creation take time. If the radio has
	// connected somewhere meanwhile, activating would cut that: check again.
	if now, err := m.environment(plan.Interface); err != nil {
		return err
	} else if now.Busy != "" {
		return fmt.Errorf("%w. %s", ErrWouldDisconnect, now.Busy)
	}
	m.logf("Hotspot aktivləşdirilir…")
	started := time.Now()
	// The password goes through stdin: not in argv, not stored in the profile.
	if _, err := m.Run.Run("802-11-wireless-security.psk:"+cfg.Password+"\n", "nmcli", "--wait", "45",
		"connection", "up", "uuid", s.UUID, "ifname", plan.Interface, "passwd-file", "/dev/stdin"); err != nil {
		return m.withLogs(explain(err), started, cfg.Password)
	}
	// Don't take nmcli's word for it: the radio must actually be an AP.
	if info, err := m.Run.Run("", "iw", "dev", plan.Interface, "info"); err != nil || !strings.Contains(info, "type AP") {
		return m.withLogs(fmt.Errorf("NetworkManager uğur bildirdi, amma %s AP rejiminə keçməyib.", plan.Interface), started, cfg.Password)
	}
	m.logf("Hotspot işləyir: \"%s\" (%s)", cfg.SSID, plan.Interface)
	return nil
}

var problemRe = regexp.MustCompile(`(?i)<warn>|<error>|fail|busy|could ?n.t|not supported|denied|timed? ?out`)

// withLogs appends what NetworkManager and wpa_supplicant actually reported,
// so the user sees the real reason and not only a guess.
func (m *Manager) withLogs(cause error, since time.Time, secret string) error {
	out, err := m.Run.Run("", "journalctl", "--no-pager", "-o", "cat",
		"--since", "@"+strconv.FormatInt(since.Unix(), 10), "-t", "NetworkManager", "-t", "wpa_supplicant")
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if problemRe.MatchString(line) {
			lines = append(lines, strings.ReplaceAll(line, secret, "***"))
		}
	}
	if err != nil || len(lines) == 0 {
		return fmt.Errorf("%w\nƏtraflı: journalctl -u NetworkManager -u wpa_supplicant -b", cause)
	}
	return fmt.Errorf("%w\nSistem loglarından:\n%s", cause, strings.Join(lines[max(0, len(lines)-6):], "\n"))
}

func addArgs(cfg Config, p Plan, uuid string) []string {
	hidden := "no"
	if cfg.Hidden {
		hidden = "yes"
	}
	args := []string{"connection", "add", "save", "no", // in memory only: gone after a reboot
		"type", "wifi", "ifname", p.Interface, "con-name", ConnectionName,
		"connection.uuid", uuid,
		"connection.autoconnect", "no",
		"802-11-wireless.mode", "ap",
		"802-11-wireless.ssid", cfg.SSID,
		"802-11-wireless.hidden", hidden,
		"802-11-wireless.band", p.Band,
		"802-11-wireless-security.key-mgmt", "wpa-psk",
		"802-11-wireless-security.proto", "rsn",
		"802-11-wireless-security.pairwise", "ccmp",
		"802-11-wireless-security.group", "ccmp",
		"802-11-wireless-security.psk-flags", "2",
		"ipv4.method", "shared", // DHCP/DNS; local-only mode blocks forwarding in the helper
		"ipv6.method", "disabled",
	}
	if p.Channel != 0 {
		args = append(args, "802-11-wireless.channel", strconv.Itoa(p.Channel))
	}
	return args
}

// StartConcurrent starts the AP+STA hotspot through the root helper. The
// caller must have the user's consent. maxSeconds > 0 stops it automatically.
func (m *Manager) StartConcurrent(cfg Config, maxSeconds int) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	unlock, err := m.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if _, ok, err := m.loadState(); err != nil {
		return err
	} else if ok {
		return errors.New("Əvvəlki hotspot qeydi var. Əvvəlcə dayandırın / təmizləyin.")
	}
	if _, _, ok, err := m.concurrent(); err != nil {
		return err
	} else if ok {
		return errors.New("Hotspot artıq qeyddədir. Əvvəlcə dayandırın / təmizləyin.")
	}
	plan, err := m.Preview(cfg)
	if err != nil {
		return err
	}
	if !plan.Concurrent {
		return errors.New("Vəziyyət dəyişib: AP+STA artıq lazım deyil. Yenidən Başlat basın.")
	}
	req, err := json.Marshal(map[string]any{"station": plan.Station, "ssid": cfg.SSID, "password": cfg.Password,
		"hidden": cfg.Hidden, "share": cfg.Share, "max_seconds": maxSeconds})
	if err != nil {
		return err
	}
	m.logf("AP+STA hotspot qurulur (%s yanında %s)…", plan.Station, plan.Interface)
	// The password goes through stdin only.
	if _, err := m.Run.Run(string(req), "pkexec", m.Helper, "ap-start"); err != nil {
		return explain(err)
	}
	m.logf("Hotspot işləyir: \"%s\" (%s)", cfg.SSID, plan.Interface)
	return nil
}

// Stop removes only what Start created.
func (m *Manager) Stop() error {
	unlock, err := m.lock()
	if err != nil {
		return err
	}
	defer unlock()
	_, _, concurrent, err := m.concurrent()
	if err != nil {
		return err
	}
	if concurrent {
		if _, err := m.Run.Run("", "pkexec", m.Helper, "ap-stop"); err != nil {
			return fmt.Errorf("təmizləmə tamamlanmadı, yenidən cəhd edin: %w", explain(err))
		}
		m.logf("Hotspot dayandırıldı.")
	}
	s, ok, err := m.loadState()
	if err != nil {
		return err
	}
	if !ok && concurrent {
		return nil
	}
	if !ok {
		m.logf("Dayandırılacaq hotspot yoxdur.")
		return nil
	}
	if err := m.cleanup(s); err != nil {
		return err
	}
	m.logf("Hotspot dayandırıldı.")
	return nil
}

// cleanup is shared by Stop, a failed Start and stale-state recovery. The
// state file is kept if anything of ours could not be removed.
func (m *Manager) cleanup(s State) error {
	exists := func() (bool, error) {
		out, err := m.Run.Run("", "nmcli", "-t", "-f", "UUID", "connection", "show")
		if err != nil {
			return false, explain(err)
		}
		return slices.Contains(strings.Fields(out), s.UUID), nil
	}
	found, err := exists()
	if err != nil {
		return err
	}
	if found {
		// Deleting an active profile also deactivates it.
		if _, err := m.Run.Run("", "nmcli", "connection", "delete", "uuid", s.UUID); err != nil {
			return explain(err)
		}
	}
	if s.Helper {
		// No record means there is nothing to undo (never applied, or rebooted).
		if _, err := os.Stat(m.HelperState); !errors.Is(err, fs.ErrNotExist) {
			if _, err := m.Run.Run("", "pkexec", m.Helper, "down"); err != nil {
				return fmt.Errorf("təmizləmə tamamlanmadı, \"Dayandır\" düyməsini yenidən basın: %w", explain(err))
			}
		}
	}
	return os.Remove(m.statePath())
}

func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// explain turns tool errors into messages a user can act on.
func explain(err error) error {
	var e *system.Error
	if !errors.As(err, &e) {
		return err
	}
	low := strings.ToLower(e.Output)
	hint := ""
	switch {
	case e.Name == "pkexec" && strings.Contains(low, "authentication agent"):
		hint = "Polkit autentifikasiya agenti işləmir."
	case e.Name == "pkexec" && (e.Code == 126 || strings.Contains(low, "not authorized")):
		hint = "Administrator icazəsi verilmədi."
	case strings.Contains(low, "not authorized") || strings.Contains(low, "insufficient privileges"):
		hint = "NetworkManager icazə vermədi (polkit)."
	case strings.Contains(low, "secrets were required"):
		hint = "NetworkManager parolu qəbul etmədi."
	case strings.Contains(low, "ip configuration could not be reserved"):
		hint = "Paylaşım başlamadı: dnsmasq quraşdırılıb? Port 53/67 başqa proqramda deyil?"
	case strings.Contains(low, "supplicant"):
		hint = "Sürücü/wpa_supplicant AP rejimini başlada bilmədi. Başqa diapazon sınayın."
	case strings.Contains(low, "no suitable device"):
		hint = "NetworkManager bu interfeysdən istifadə edə bilmir."
	case strings.Contains(low, "executable file not found"):
		hint = "Tələb olunan proqram quraşdırılmayıb."
	default:
		return e
	}
	return fmt.Errorf("%s\nTexniki məlumat: %w", hint, e)
}
