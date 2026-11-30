// Package settings stores user preferences in ~/.config/hotspothc (0600).
package settings

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"hotspothc/internal/hotspot"
)

// Settings is the persisted document. The password is plain text in a file only
// the user can read, and only when RememberPassword is on.
type Settings struct {
	hotspot.Config
	RememberPassword bool `json:"remember_password"`
}

// Defaults has a fresh random password, never a shared one.
func Defaults() Settings {
	return Settings{
		Config:           hotspot.Config{SSID: "Hotspothc", Password: rand.Text()[:12], Band: "auto", Share: true},
		RememberPassword: true,
	}
}

// Path returns the settings file location.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "hotspothc", "settings.json"), err
}

// LoadOrImport is Load, but on first run takes over the settings saved under
// the app's former name. The old file is left in place.
func LoadOrImport(path string) (Settings, error) {
	old := filepath.Join(filepath.Dir(filepath.Dir(path)), "cachy-hotspot", "settings.json")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(old); err == nil {
			data, err := os.ReadFile(old)
			s := Defaults()
			if err == nil {
				err = json.Unmarshal(data, &s) // obsolete keys are ignored
			}
			if err != nil {
				return Defaults(), err
			}
			if s.SSID == "CachyFi" { // the old default name
				s.SSID = "Hotspothc"
			}
			return s, nil
		}
	}
	return Load(path)
}

// Load returns the defaults when the file is missing. A corrupt file is moved
// aside, not silently overwritten.
func Load(path string) (Settings, error) {
	s := Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	loaded := s
	loaded.Password = ""
	if err := json.Unmarshal(data, &loaded); err != nil {
		os.Rename(path, path+".corrupt")
		return s, err
	}
	return loaded, nil
}

// Save writes atomically with mode 0600.
func Save(path string, s Settings) error {
	if !s.RememberPassword {
		s.Password = ""
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
