package hotspot

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"hotspothc/internal/devices"
)

// Device is one row of the device list.
type Device struct {
	MAC, Name, IP string
	Custom        string // the name the user gave, if any
	Connected     bool
	Up, Down      uint64
}

// DeviceReport is everything the app shows about clients.
type DeviceReport struct {
	Connected int
	Up, Down  uint64 // all devices, including ones that left
	Devices   []Device
}

func (m *Manager) namesPath() string { return filepath.Join(m.StateDir, "names.json") }
func (m *Manager) statsPath() string { return filepath.Join(m.StateDir, "stats.json") }

func (m *Manager) names() (map[string]string, error) {
	names := map[string]string{}
	err := devices.ReadJSON(m.namesPath(), &names)
	return names, err
}

// Rename stores the user's name for a MAC; an empty name removes it.
func (m *Manager) Rename(mac, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	names, err := m.names()
	if err != nil {
		return err
	}
	mac = strings.ToLower(mac)
	if name = devices.Clean(name); name == "" {
		delete(names, mac)
	} else {
		names[mac] = name
	}
	return devices.WriteJSON(m.namesPath(), names, -1)
}

// Devices merges the live stations of a running hotspot with the history.
// AP+STA history is written by the root watcher; a NetworkManager hotspot has
// no root process collecting it, so the app records it here.
func (m *Manager) Devices(st Status) (DeviceReport, error) {
	var report DeviceReport
	names, err := m.names()
	if err != nil {
		return report, err
	}
	own, err := devices.LoadLedger(m.statsPath())
	if err != nil {
		return report, err
	}
	root := &devices.Ledger{}
	if m.APStats != "" {
		// Read only: LoadLedger would try to move a root file aside.
		if err := devices.ReadJSON(m.APStats, root); err != nil {
			return report, err
		}
	}

	live := map[string]bool{}
	ips := map[string]string{}
	if st.Active {
		iface := st.State.Interface
		out, err := m.Run.Run("", "iw", "dev", iface, "station", "dump")
		if err != nil {
			return report, explain(err)
		}
		stations := devices.ParseStations(out)
		for _, s := range stations {
			if s.Authorized {
				live[s.MAC] = true
			}
		}
		if out, err := m.Run.Run("", "ip", "-4", "neigh", "show", "dev", iface); err == nil {
			ips = devices.ParseNeighbours(out)
		}
		leases, _ := os.ReadFile(m.APLeases)
		addresses := devices.ParseLeases(string(leases))
		for mac, ip := range ips {
			if a := addresses[mac]; a.IP == "" {
				addresses[mac] = devices.Address{IP: ip, Hostname: a.Hostname}
			}
		}
		if st.State.Concurrent {
			// Applied in memory only, so the numbers are current.
			root.Update(st.State.Session, stations, addresses)
		} else {
			own.Update(st.State.UUID, stations, addresses)
			if err := devices.WriteJSON(m.statsPath(), own, -1); err != nil {
				return report, err
			}
		}
	}

	byMAC := map[string]*Device{}
	for _, ledger := range []*devices.Ledger{own, root} {
		for mac, e := range ledger.Devices {
			d := byMAC[mac]
			if d == nil {
				d = &Device{MAC: mac, Connected: live[mac]}
				byMAC[mac] = d
			}
			d.Up, d.Down = d.Up+e.Up, d.Down+e.Down
			if e.IP != "" {
				d.IP = e.IP
			}
			if d.Name == "" {
				d.Name = devices.Clean(e.Hostname)
			}
		}
	}
	for mac := range live {
		if byMAC[mac] == nil {
			byMAC[mac] = &Device{MAC: mac, Connected: true}
		}
	}
	for mac, d := range byMAC {
		d.Custom = names[mac]
		if d.Custom != "" {
			d.Name = d.Custom
		}
		if d.Name == "" {
			d.Name = mac
		}
		if d.Connected {
			report.Connected++
		}
		report.Up, report.Down = report.Up+d.Up, report.Down+d.Down
		report.Devices = append(report.Devices, *d)
	}
	// Connected first, then by MAC so rows don't jump around.
	slices.SortFunc(report.Devices, func(a, b Device) int {
		if a.Connected != b.Connected {
			if a.Connected {
				return -1
			}
			return 1
		}
		return strings.Compare(a.MAC, b.MAC)
	})
	return report, nil
}
