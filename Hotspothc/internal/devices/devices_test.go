package devices

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dump = `Station 7A:BB:8C:B7:36:86 (on hcap0)
	inactive time:	10 ms
	rx bytes:	1000
	rx packets:	7
	tx bytes:	5000
	authorized:	yes
	connected time:	30 seconds
Station aa:aa:aa:aa:aa:aa (on hcap0)
	rx bytes:	50
	tx bytes:	60
	authorized:	no
	connected time:	2 seconds
`

func TestParse(t *testing.T) {
	s := ParseStations(dump)
	if len(s) != 2 || s[0] != (Station{MAC: "7a:bb:8c:b7:36:86", Rx: 1000, Tx: 5000, Seconds: 30, Authorized: true}) || s[1].Authorized {
		t.Fatalf("%+v", s)
	}
	l := ParseLeases("1 7a:bb:8c:b7:36:86 10.42.42.162 telefon 01:7a\n2 bb:bb:bb:bb:bb:bb 10.42.42.9 * *\n")
	if l["7a:bb:8c:b7:36:86"] != (Address{"10.42.42.162", "telefon"}) || l["bb:bb:bb:bb:bb:bb"].Hostname != "" {
		t.Fatal(l)
	}
	n := ParseNeighbours("10.42.42.5 lladdr AA:BB:CC:DD:EE:FF REACHABLE\n10.42.42.6  FAILED\n")
	if len(n) != 1 || n["aa:bb:cc:dd:ee:ff"] != "10.42.42.5" {
		t.Fatal(n)
	}
	if Clean(" a\x00\nb‮ ") != "ab" || len([]rune(Clean(strings.Repeat("ə", 99)))) != 40 {
		t.Fatalf("%q", Clean(" a\x00\nb "))
	}
}

func TestLedgerNeverEstimatesOrDoubleCounts(t *testing.T) {
	const mac = "7a:bb:8c:b7:36:86"
	l := &Ledger{}
	st := func(rx, tx, secs uint64) []Station {
		return []Station{{MAC: mac, Rx: rx, Tx: tx, Seconds: secs, Authorized: true}}
	}
	check := func(step string, up, down uint64) {
		t.Helper()
		if e := l.Devices[mac]; e.Up != up || e.Down != down {
			t.Fatal(step, e.Up, e.Down)
		}
	}
	l.Update("s1", st(100, 1000, 2), map[string]Address{mac: {"10.0.0.2", "phone"}})
	check("first", 100, 1000)
	l.Update("s1", st(150, 1500, 4), nil)
	check("delta", 150, 1500)
	l.Update("s1", st(150, 1500, 4), nil)
	check("same sample twice", 150, 1500)
	l.Update("s1", nil, nil)
	if l.Devices[mac].Live {
		t.Fatal("left device still live")
	}
	check("history kept", 150, 1500)
	l.Update("s1", st(10, 20, 1), map[string]Address{mac: {"10.0.0.9", ""}})
	check("reconnect", 160, 1520)
	if l.Devices[mac].IP != "10.0.0.9" || l.Devices[mac].Hostname != "phone" {
		t.Fatal(l.Devices[mac])
	}
	l.Update("s1", st(5, 5, 60), nil) // counters went backwards: reset
	check("counter reset", 165, 1525)
	l.Update("s2", st(500, 500, 90), nil) // new hotspot run
	check("new session", 665, 2025)
}

func TestFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d", "stats.json")
	l := &Ledger{}
	l.Update("x", ParseStations(dump), nil)
	if err := WriteJSON(path, l, -1); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	got, err := LoadLedger(path)
	if err != nil || got.Devices["7a:bb:8c:b7:36:86"].Down != 5000 || got.Devices["aa:aa:aa:aa:aa:aa"] != nil {
		t.Fatal(got, err)
	}
	if err := WriteJSON(path, l, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatal(info.Mode())
	}
	os.WriteFile(path, []byte("{broken"), 0o600)
	if got, err = LoadLedger(path); err != nil || len(got.Devices) != 0 {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatal(err)
	}
}
