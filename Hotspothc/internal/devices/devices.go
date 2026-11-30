// Package devices turns the kernel's per-station counters into a persistent
// per-MAC history. Numbers come only from real counters; nothing is estimated.
package devices

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// MaxClients is how many devices may be connected at once.
const MaxClients = 8

const maxHistory = 256

// Station is one entry of `iw dev X station dump`.
type Station struct {
	MAC        string
	Rx, Tx     uint64 // bytes received from / sent to the device by the AP
	Seconds    uint64 // since it associated
	Authorized bool   // passed the password check
}

// ParseStations parses `iw dev X station dump`.
func ParseStations(out string) []Station {
	var list []Station
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "Station "); ok {
			mac, _, _ := strings.Cut(rest, " ")
			list = append(list, Station{MAC: strings.ToLower(mac), Authorized: true})
			continue
		}
		if len(list) == 0 {
			continue
		}
		key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		n, _ := strconv.ParseUint(fields[0], 10, 64)
		s := &list[len(list)-1]
		switch key {
		case "rx bytes":
			s.Rx = n
		case "tx bytes":
			s.Tx = n
		case "connected time":
			s.Seconds = n
		case "authorized":
			s.Authorized = fields[0] == "yes"
		}
	}
	return list
}

// Address is what DHCP or the neighbour table knows about a MAC. It never
// decides whether a device is connected.
type Address struct{ IP, Hostname string }

// ParseLeases reads a dnsmasq lease file: expiry MAC IP hostname client-id.
func ParseLeases(text string) map[string]Address {
	m := map[string]Address{}
	for _, line := range strings.Split(text, "\n") {
		if f := strings.Fields(line); len(f) >= 4 {
			name := ""
			if f[3] != "*" {
				name = Clean(f[3])
			}
			m[strings.ToLower(f[1])] = Address{f[2], name}
		}
	}
	return m
}

// ParseNeighbours reads `ip -4 neigh show dev X`: IP lladdr MAC STATE.
func ParseNeighbours(text string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if i := slices.Index(f, "lladdr"); i > 0 && i+1 < len(f) {
			m[strings.ToLower(f[i+1])] = f[0]
		}
	}
	return m
}

// Clean makes a device-supplied or user-typed name safe to store and show.
func Clean(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, "")))
	if r := []rune(name); len(r) > 40 {
		name = string(r[:40])
	}
	return name
}

// Entry is one device's history. Upload is device to internet.
type Entry struct {
	Up       uint64 `json:"up"`
	Down     uint64 `json:"down"`
	IP       string `json:"ip,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	// Position of the counters at the last sample.
	Live    bool   `json:"live,omitempty"`
	LastRx  uint64 `json:"last_rx,omitempty"`
	LastTx  uint64 `json:"last_tx,omitempty"`
	Seconds uint64 `json:"seconds,omitempty"`
	Seen    int64  `json:"seen"` // sample number, to forget the oldest first
}

// Ledger is the history of all devices, keyed by MAC so that a changed IP
// never moves traffic to another device.
type Ledger struct {
	Session string            `json:"session"` // the hotspot run the positions belong to
	Samples int64             `json:"samples"`
	Devices map[string]*Entry `json:"devices"`
}

// Update adds what the counters moved since the last sample.
func (l *Ledger) Update(session string, stations []Station, addresses map[string]Address) {
	if l.Devices == nil {
		l.Devices = map[string]*Entry{}
	}
	if session != l.Session { // a new hotspot run: all counters started from zero
		l.Session = session
		for _, e := range l.Devices {
			e.Live = false
		}
	}
	l.Samples++
	present := map[string]bool{}
	for _, s := range stations {
		if !s.Authorized {
			continue
		}
		present[s.MAC] = true
		e := l.Devices[s.MAC]
		if e == nil {
			e = &Entry{}
			l.Devices[s.MAC] = e
		}
		// A reconnect resets the kernel counters.
		if e.Live && s.Seconds >= e.Seconds && s.Rx >= e.LastRx && s.Tx >= e.LastTx {
			e.Up += s.Rx - e.LastRx
			e.Down += s.Tx - e.LastTx
		} else {
			e.Up += s.Rx
			e.Down += s.Tx
		}
		e.Live, e.LastRx, e.LastTx, e.Seconds, e.Seen = true, s.Rx, s.Tx, s.Seconds, l.Samples
	}
	for mac, e := range l.Devices {
		if !present[mac] {
			e.Live = false
		}
		if a, ok := addresses[mac]; ok {
			if a.IP != "" {
				e.IP = a.IP
			}
			if a.Hostname != "" {
				e.Hostname = a.Hostname
			}
		}
	}
	for len(l.Devices) > maxHistory {
		oldest := ""
		for mac, e := range l.Devices {
			if !e.Live && (oldest == "" || e.Seen < l.Devices[oldest].Seen) {
				oldest = mac
			}
		}
		delete(l.Devices, oldest)
	}
}

// ReadJSON loads a small JSON file; a missing file leaves v unchanged.
func ReadJSON(path string, v any) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// WriteJSON replaces path atomically with mode 0600, or, when gid >= 0, mode
// 0640 readable by that group.
func WriteJSON(path string, v any, gid int) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	mode := fs.FileMode(0o700)
	if gid >= 0 {
		mode = 0o755
	}
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(data)
	if gid >= 0 {
		werr = errors.Join(werr, tmp.Chown(-1, gid), tmp.Chmod(0o640))
	}
	if err := errors.Join(werr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// LoadLedger returns an empty ledger when there is none or it is unreadable
// junk; a read error other than that is reported.
func LoadLedger(path string) (*Ledger, error) {
	l := &Ledger{}
	err := ReadJSON(path, l)
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &kind) {
		os.Rename(path, path+".corrupt") // keep it, don't overwrite
		return &Ledger{}, nil
	}
	return l, err
}
