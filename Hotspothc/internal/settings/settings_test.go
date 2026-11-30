package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d", "settings.json")
	s := Defaults()
	s.SSID, s.Share = "x", false
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	got, err := Load(path)
	if err != nil || got != s {
		t.Fatal(got, err)
	}
	s.RememberPassword = false
	Save(path, s)
	if got, _ = Load(path); got.Password != "" {
		t.Fatal("password stored although not remembered")
	}
}

func TestCorruptIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte("{"), 0o600)
	if _, err := Load(path); err == nil {
		t.Fatal("expected error")
	}
	if _, err := os.Stat(path + ".corrupt"); err != nil {
		t.Fatal(err)
	}
}

func TestImportsOldSettings(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "cachy-hotspot"), 0o700)
	os.WriteFile(filepath.Join(root, "cachy-hotspot", "settings.json"),
		[]byte(`{"ssid":"CachyFi","password":"password1","dark":false}`), 0o600)
	s, err := LoadOrImport(filepath.Join(root, "hotspothc", "settings.json"))
	if err != nil || s.SSID != "Hotspothc" || s.Password != "password1" {
		t.Fatal(s, err)
	}
}
