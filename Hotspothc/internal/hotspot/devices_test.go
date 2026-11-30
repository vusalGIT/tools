package hotspot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stations answers `iw ... station dump` and the neighbour table.
type stations struct{ dump, neigh string }

func (s *stations) Run(_, name string, args ...string) (string, error) {
	if name == "iw" && args[len(args)-1] == "dump" {
		return s.dump, nil
	}
	if name == "ip" {
		return s.neigh, nil
	}
	return "", nil
}

func station(mac string, rx, tx, secs string, authorized string) string {
	return "Station " + mac + " (on hcap0)\n\trx bytes:\t" + rx + "\n\ttx bytes:\t" + tx +
		"\n\tauthorized:\t" + authorized + "\n\tconnected time:\t" + secs + " seconds\n"
}

const phone, laptop = "7a:bb:8c:b7:36:86", "aa:bb:cc:dd:ee:01"

func deviceManager(t *testing.T) (*Manager, *stations) {
	d := t.TempDir()
	f := &stations{}
	m := &Manager{Run: f, StateDir: filepath.Join(d, "user"), APStats: filepath.Join(d, "root.json"), APLeases: filepath.Join(d, "leases")}
	os.WriteFile(m.APLeases, []byte("1 "+phone+" 10.42.42.162 telefon *\n1 "+laptop+" 10.42.42.7 * *\n"), 0o644)
	return m, f
}

func TestDevicesConcurrent(t *testing.T) {
	m, f := deviceManager(t)
	st := Status{Active: true, State: State{Interface: "hcap0", Concurrent: true, Session: "s1"}}
	// The root watcher's history: this phone used 100/1000 in an earlier run.
	os.WriteFile(m.APStats, []byte(`{"session":"old","devices":{"`+phone+`":{"up":100,"down":1000,"ip":"10.0.0.1","hostname":"telefon"}}}`), 0o644)
	// The laptop has a lease but only the phone is associated and authorised.
	f.dump = station(phone, "5", "50", "3", "yes") + station(laptop, "9", "9", "1", "no")
	r, err := m.Devices(st)
	if err != nil || r.Connected != 1 || len(r.Devices) != 1 {
		t.Fatalf("a lease or failed password must not count: %+v %v", r, err)
	}
	d := r.Devices[0]
	if d.Name != "telefon" || d.IP != "10.42.42.162" || d.Up != 105 || d.Down != 1050 || r.Down != 1050 || !d.Connected {
		t.Fatalf("%+v", d)
	}
	if _, err := os.Stat(m.statsPath()); err == nil {
		t.Fatal("the app must not duplicate the watcher's history")
	}
	f.dump = ""
	if r, _ = m.Devices(Status{}); r.Connected != 0 || len(r.Devices) != 1 || r.Devices[0].Up != 100 {
		t.Fatalf("history lost: %+v", r)
	}
}

func TestDevicesNetworkManagerKeepsHistory(t *testing.T) {
	m, f := deviceManager(t)
	st := Status{Active: true, State: State{Interface: "wlan1", UUID: "u1"}}
	f.dump = station(laptop, "10", "20", "5", "yes")
	f.neigh = "10.42.0.9 lladdr " + laptop + " REACHABLE\n"
	os.Remove(m.APLeases)
	r, err := m.Devices(st)
	if err != nil || r.Devices[0].Name != laptop || r.Devices[0].IP != "10.42.0.9" {
		t.Fatalf("%+v %v", r, err)
	}
	st.State.UUID = "u2" // stopped and started again
	f.dump = station(laptop, "1", "2", "9", "yes")
	if r, _ = m.Devices(st); r.Up != 11 || r.Down != 22 {
		t.Fatalf("%+v", r)
	}
}

func TestRename(t *testing.T) {
	m, f := deviceManager(t)
	f.dump = station(phone, "1", "1", "1", "yes")
	st := Status{Active: true, State: State{Interface: "hcap0", Concurrent: true, Session: "s"}}
	if err := m.Rename(strings.ToUpper(phone), "  Anamın telefonu\n"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(m.namesPath()); info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	if r, _ := m.Devices(st); r.Devices[0].Name != "Anamın telefonu" {
		t.Fatal(r.Devices[0].Name)
	}
	m.Rename(phone, "")
	if r, _ := m.Devices(st); r.Devices[0].Name != "telefon" {
		t.Fatal(r.Devices[0].Name)
	}
}
