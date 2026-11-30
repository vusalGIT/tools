// Package helper is the only code that runs as root. It can do two things:
// add/remove its own UFW rules and add/remove its own nftables table. It
// trusts none of its arguments.
package helper

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"hotspothc/internal/devices"
	"hotspothc/internal/system"
)

const (
	tag   = "hotspothc"
	table = "hotspothc"
)

var ifaceRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]{0,14}$`)

// Record is what has been applied and must be undone.
type Record struct {
	UFW      [][]string `json:"ufw,omitempty"` // rules we added
	Blocking bool       `json:"blocking,omitempty"`
	Limit    bool       `json:"limit,omitempty"` // the client-limit watcher runs
}

const limitUnit = "hotspothc-limit.service"

// Helper holds its dependencies so tests can fake the system.
type Helper struct {
	Run              system.Runner
	SysNet, StateDir string
	UFWConf, UFW, NF string
	IW, SystemdRun   string
	Systemctl, Self  string
	Sleep            func(time.Duration)
}

// New uses absolute tool paths and ignores the caller's environment.
func New() *Helper {
	return &Helper{
		Run:    system.Exec{Env: []string{"PATH=/usr/bin"}},
		SysNet: "/sys/class/net",
		// Not /run: UFW rules survive a reboot, so their record must too.
		StateDir: "/var/lib/hotspothc",
		UFWConf:  "/etc/ufw/ufw.conf",
		UFW:      "/usr/bin/ufw", NF: "/usr/bin/nft",
		IW: "/usr/bin/iw", SystemdRun: "/usr/bin/systemd-run", Systemctl: "/usr/bin/systemctl",
		Sleep: time.Sleep,
	}
}

func (h *Helper) recordPath() string { return filepath.Join(h.StateDir, "helper.json") }

func (h *Helper) save(r Record) error {
	data, _ := json.Marshal(r)
	if err := os.MkdirAll(h.StateDir, 0o755); err != nil {
		return err
	}
	// Atomic: a truncated record would make cleanup impossible.
	tmp := h.recordPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, h.recordPath())
}

func (h *Helper) wireless(iface string) bool {
	_, err := os.Stat(filepath.Join(h.SysNet, iface, "phy80211"))
	return err == nil && ifaceRe.MatchString(iface)
}

func (h *Helper) run(name string, args ...string) (string, error) {
	return h.Run.Run("", name, args...)
}

// Up opens the firewall for DHCP/DNS (and forwarding, if share) on iface.
// share=false blocks forwarding: local network only.
func (h *Helper) Up(iface string, share bool) (err error) {
	if !h.wireless(iface) {
		return fmt.Errorf("%q is not a wireless interface", iface)
	}
	if err := h.Down(); err != nil {
		return err
	}
	var r Record
	defer func() {
		if err != nil {
			err = errors.Join(err, h.Down())
		}
	}()
	if err := h.save(r); err != nil {
		return err
	}

	conf, _ := os.ReadFile(h.UFWConf)
	if slices.Contains(strings.Fields(strings.ToLower(string(conf))), "enabled=yes") {
		rules := [][]string{
			{"allow", "in", "on", iface, "to", "any", "port", "67", "proto", "udp"},
			{"allow", "in", "on", iface, "to", "any", "port", "53"},
		}
		if share {
			rules = append(rules, []string{"route", "allow", "in", "on", iface})
		}
		for _, rule := range rules {
			out, err := h.run(h.UFW, append(slices.Clone(rule), "comment", tag)...)
			if err != nil {
				return err
			}
			if Added(out) {
				r.UFW = append(r.UFW, rule)
				if err := h.save(r); err != nil {
					return err
				}
			}
		}
	}

	// NetworkManager has no client limit, so a watcher enforces it.
	r.Limit = true
	if err := h.save(r); err != nil {
		return err
	}
	if _, err := h.run(h.SystemdRun, "--unit="+limitUnit, "--collect", "--quiet", "--", h.Self, "limit-watch", iface); err != nil {
		return err
	}

	if !share {
		rules := fmt.Sprintf("table inet %s {\n chain forward {\n  type filter hook forward priority -10; policy accept;\n"+
			"  iifname \"%s\" drop\n  oifname \"%s\" drop\n }\n}\n", table, iface, iface)
		if _, err := h.Run.Run(rules, h.NF, "-f", "-"); err != nil {
			return err
		}
		r.Blocking = true
		if err := h.save(r); err != nil {
			return err
		}
	}
	return nil
}

// Added reports whether ufw created the rule. If any part of it (IPv4 or IPv6)
// already existed, it is the user's and must never be deleted.
func Added(out string) bool {
	return (strings.Contains(out, "Rule added") || strings.Contains(out, "Rules updated")) &&
		!strings.Contains(out, "Skipping") && !strings.Contains(out, "Rule updated")
}

// DeleteArgs turns an added rule into the matching ufw delete command.
func DeleteArgs(rule []string) []string {
	if rule[0] == "route" {
		return append([]string{"route", "delete"}, rule[1:]...)
	}
	return append([]string{"delete"}, rule...)
}

// Down undoes the record. Without one it does nothing.
func (h *Helper) Down() error {
	data, err := os.ReadFile(h.recordPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var r Record
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", h.recordPath(), err)
	}
	var errs []error
	var left Record
	if r.Limit {
		if out, err := h.run(h.Systemctl, "show", "-p", "LoadState", "--value", limitUnit); err != nil || strings.TrimSpace(out) != "not-found" {
			if _, err := h.run(h.Systemctl, "stop", limitUnit); err != nil {
				errs, left.Limit = append(errs, err), true
			}
		}
	}
	for _, rule := range r.UFW {
		if _, err := h.run(h.UFW, DeleteArgs(rule)...); err != nil {
			errs, left.UFW = append(errs, err), append(left.UFW, rule)
		}
	}
	if r.Blocking {
		if _, err := h.run(h.NF, "delete", "table", "inet", table); err != nil && !strings.Contains(err.Error(), "No such file") {
			errs, left.Blocking = append(errs, err), true
		}
	}
	if len(errs) > 0 {
		return errors.Join(append(errs, h.save(left))...)
	}
	return os.Remove(h.recordPath())
}

// Surplus returns the devices beyond the limit, the newest first to go.
func Surplus(stations []devices.Station) []string {
	var list []devices.Station
	for _, s := range stations {
		if s.Authorized {
			list = append(list, s)
		}
	}
	if len(list) <= devices.MaxClients {
		return nil
	}
	slices.SortStableFunc(list, func(a, b devices.Station) int { return cmp.Compare(b.Seconds, a.Seconds) })
	var out []string
	for _, s := range list[devices.MaxClients:] {
		out = append(out, s.MAC)
	}
	return out
}

// EnforceLimit disconnects surplus devices from iface until it stops being an
// access point.
func (h *Helper) EnforceLimit(iface string) error {
	if !h.wireless(iface) {
		return fmt.Errorf("%q is not a wireless interface", iface)
	}
	missing := 0
	for missing < 30 { // the hotspot is activated shortly after this starts
		info, err := h.run(h.IW, "dev", iface, "info")
		if err != nil || !strings.Contains(info, "type AP") {
			missing++
		} else {
			missing = 0
			if out, err := h.run(h.IW, "dev", iface, "station", "dump"); err == nil {
				for _, mac := range Surplus(devices.ParseStations(out)) {
					h.run(h.IW, "dev", iface, "station", "del", mac)
				}
			}
		}
		h.Sleep(2 * time.Second)
	}
	return nil
}
