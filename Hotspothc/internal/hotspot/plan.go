package hotspot

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// APInterface is the virtual interface of the AP+STA mode.
const APInterface = "hcap0"

// ConnectionName is the NetworkManager profile name; the profile is always
// addressed by the UUID we generated, never by this name.
const ConnectionName = "hotspothc"

// ErrWouldDisconnect means starting would take the radio away from a live
// connection. The app never does that, so the hotspot is not started.
var ErrWouldDisconnect = errors.New("Hotspot başladılmır: mövcud bağlantı kəsilərdi")

// ErrNeedsConsent means the hotspot has to run beside the Wi-Fi connection,
// which is started with StartConcurrent.
var ErrNeedsConsent = errors.New("hotspot Wi-Fi bağlantısının yanında başladılmalıdır")

// Uplink is a device that currently has a default route.
type Uplink struct{ Device, Type string }

func (u Uplink) String() string {
	kind := map[string]string{"ethernet": "Ethernet/USB", "wifi": "Wi-Fi", "gsm": "mobil modem", "tun": "VPN"}[u.Type]
	if kind == "" {
		return u.Device
	}
	return u.Device + " (" + kind + ")"
}

// Environment is the observed system state a plan is made from.
type Environment struct {
	Base        Interface
	Cap         Capability
	Busy        string   // why Base's radio is in use; "" = free
	Kept        []string // Wi-Fi connections that are up and stay up
	Uplinks     []Uplink
	HelperReady bool
	UFW         bool
	ToolsReady  bool // hostapd and dnsmasq are installed
	Alone       bool // no other network interface uses Base's radio
}

// Plan is how the hotspot will be brought up. The access point always runs on
// a free radio's own interface.
type Plan struct {
	Interface string
	Band      string
	Channel   int // 0: let NetworkManager choose
	Share     bool
	UseHelper bool
	// Concurrent: Interface is a virtual AP beside Station, on its channel.
	Concurrent bool
	Station    string
	Uplinks    []Uplink // internet sources, never the hotspot's own radio
	Kept       []string
	Notes      []string
}

// Summary tells the user, before Start, what happens to their connection.
func (p Plan) Summary() string {
	lines := []string{"✔ Mövcud bağlantılar qorunacaq. Hotspot boş " + p.Interface + " kartında açılacaq."}
	if p.Concurrent {
		lines = []string{fmt.Sprintf("✔ %s bağlantısı saxlanılacaq; hotspot onun yanında, kanal %d.", p.Station, p.Channel)}
	}
	if len(p.Kept) > 0 {
		lines = append(lines, "Qalan Wi-Fi bağlantıları: "+strings.Join(p.Kept, ", "))
	}
	switch {
	case !p.Share:
		lines = append(lines, "Rejim: yalnız lokal şəbəkə (internet paylaşılmır).")
	case len(p.Uplinks) > 0:
		names := make([]string, len(p.Uplinks))
		for i, u := range p.Uplinks {
			names[i] = u.String()
		}
		lines = append(lines, "İnternet mənbəyi: "+strings.Join(names, ", "))
	}
	return strings.Join(append(lines, p.Notes...), "\n")
}

// MakePlan chooses the channel and decides whether root help is needed.
func MakePlan(cfg Config, env Environment) (Plan, error) {
	base := env.Base
	p := Plan{Interface: base.Name, Share: cfg.Share, Kept: env.Kept}
	if !env.Cap.AP {
		return p, fmt.Errorf("%s adapteri AP (hotspot) rejimini dəstəkləmir: \"iw list\" nəticəsində AP yoxdur. Başqa adapter lazımdır.", base.Name)
	}
	if env.Busy != "" {
		return concurrentPlan(cfg, env, p)
	}

	band := cfg.Band
	if band == "auto" {
		band = ""
	}
	var err error
	if p.Band, p.Channel, err = ownChannel(band, env.Cap.APFreqs); err != nil {
		return p, err
	}

	for _, u := range env.Uplinks {
		if u.Device != base.Name {
			p.Uplinks = append(p.Uplinks, u)
		}
	}
	if cfg.Share && len(p.Uplinks) == 0 {
		p.Notes = append(p.Notes, "XƏBƏRDARLIQ: internet mənbəyi (Ethernet, USB modem, ikinci Wi-Fi) yoxdur. Qoşulan cihazlarda internet olmayacaq.")
	}
	// The helper opens the firewall and enforces the client limit.
	if !env.HelperReady {
		return p, errors.New("Köməkçi proqram quraşdırılmayıb (./install.sh): cihaz limiti onsuz tətbiq oluna bilməz.")
	}
	p.UseHelper = true
	return p, nil
}

// concurrentPlan keeps the busy station and puts the AP beside it, or says
// exactly why that isn't possible.
func concurrentPlan(cfg Config, env Environment, p Plan) (Plan, error) {
	base := env.Base
	band, channel := ChannelOf(base.Freq)
	why := ""
	switch {
	case !env.Cap.Concurrent:
		why = "Kart eyni vaxtda Station və AP rejimini elan etmir."
	case base.Type != "managed" || base.SSID == "":
		why = "Kart başqa məqsədlə istifadə olunur."
	case !slices.Contains(env.Cap.APFreqs, base.Freq):
		why = fmt.Sprintf("Wi-Fi %d MHz kanalındadır; kart orada AP aça bilmir (DFS, \"no IR\" və ya 6 GHz). 2.4 GHz şəbəkəyə qoşulun.", base.Freq)
	case !env.Alone:
		why = "Eyni radioda artıq başqa interfeys var."
	case !env.HelperReady:
		why = "Köməkçi proqram quraşdırılmayıb (./install.sh)."
	case !env.ToolsReady:
		why = "hostapd və dnsmasq quraşdırılmalıdır."
	}
	if why != "" {
		return p, fmt.Errorf("%w. %s", ErrWouldDisconnect, why)
	}
	p.Concurrent, p.UseHelper = true, true
	p.Station, p.Interface = base.Name, APInterface
	p.Band, p.Channel = band, channel
	for _, u := range env.Uplinks {
		p.Uplinks = append(p.Uplinks, u) // the station's own link is a valid uplink
	}
	if cfg.Share && len(p.Uplinks) == 0 {
		p.Notes = append(p.Notes, "XƏBƏRDARLIQ: internet mənbəyi yoxdur.")
	}
	if cfg.Band != "" && cfg.Band != "auto" && cfg.Band != band {
		p.Notes = append(p.Notes, "Seçdiyiniz diapazon tətbiq olunmur: hotspot Wi-Fi ilə eyni kanalda olmalıdır.")
	}
	return p, nil
}

// ownChannel picks a channel when the hotspot isn't tied to a Wi-Fi link.
func ownChannel(band string, allowed []int) (string, int, error) {
	if band == "" {
		return "bg", 0, nil
	}
	preferred := []int{6, 1, 11}
	if band == "a" {
		preferred = []int{36, 149, 40, 44, 48, 153, 157, 161}
	}
	for _, ch := range preferred {
		for _, f := range allowed {
			if b, n := ChannelOf(f); b == band && n == ch {
				return band, ch, nil
			}
		}
	}
	return "", 0, errors.New("Bu kart seçilmiş diapazonda şəbəkə aça bilmir. \"Avtomatik\" və ya 2.4 GHz seçin.")
}
