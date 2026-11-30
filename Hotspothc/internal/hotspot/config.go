package hotspot

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Config is what the user chooses.
type Config struct {
	SSID      string `json:"ssid"`
	Password  string `json:"password,omitempty"`
	Interface string `json:"interface"` // "" = automatic
	Band      string `json:"band"`      // "auto", "bg", "a"
	Share     bool   `json:"share"`     // share the internet connection
	Hidden    bool   `json:"hidden"`
}

// Validate rejects values NetworkManager or WPA2 can't take.
func (c Config) Validate() error {
	if n := len(c.SSID); n < 1 || n > 32 || !utf8.ValidString(c.SSID) {
		return errors.New("Şəbəkə adı (SSID) 1–32 bayt olmalıdır.")
	}
	if strings.ContainsAny(c.SSID, "\x00\r\n") {
		return errors.New("Şəbəkə adında yeni sətir və ya NUL simvolu ola bilməz.")
	}
	if n := len(c.Password); n < 8 || n > 63 {
		return errors.New("Parol 8–63 simvol olmalıdır.")
	}
	for _, r := range c.Password {
		if r < 0x20 || r > 0x7e {
			return errors.New("Parolda yalnız ASCII simvolları ola bilər (ə, ö, ü və s. olmaz).")
		}
	}
	// nmcli trims whitespace around values read from a passwd-file.
	if c.Password != strings.TrimSpace(c.Password) {
		return errors.New("Parol boşluqla başlaya və ya bitə bilməz.")
	}
	switch c.Band {
	case "", "auto", "bg", "a":
		return nil
	}
	return errors.New("Naməlum diapazon.")
}
