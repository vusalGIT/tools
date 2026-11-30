package hotspot

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Interface is a wireless network interface as reported by `iw dev`.
type Interface struct {
	Name, Phy, Type, SSID string
	Freq                  int // MHz of the current channel, 0 if none
}

// Capability is what a radio can do, from `iw phy <phy> info`.
type Capability struct {
	AP          bool
	Concurrent  bool  // an AP and a station interface can exist together
	SameChannel bool  // ...but only on one channel
	APFreqs     []int // MHz where this radio may start a network
}

var (
	freqRe    = regexp.MustCompile(`\((\d+) MHz\)`)
	apFreqRe  = regexp.MustCompile(`^\* (\d+)(?:\.\d+)? MHz \[\d+\](.*)$`)
	groupRe   = regexp.MustCompile(`#\{([^}]*)\}\s*<=\s*(\d+)`)
	totalRe   = regexp.MustCompile(`total\s*<=\s*(\d+)`)
	channelRe = regexp.MustCompile(`#channels\s*<=\s*(\d+)`)
)

// ParseDev parses `iw dev`.
func ParseDev(text string) []Interface {
	var list []Interface
	phy, cur := "", -1
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		key, value, _ := strings.Cut(line, " ")
		switch {
		case strings.HasPrefix(line, "phy#"):
			phy, cur = "phy"+line[4:], -1
		case key == "Interface":
			list = append(list, Interface{Name: value, Phy: phy})
			cur = len(list) - 1
		case strings.HasPrefix(line, "Unnamed/"):
			cur = -1 // P2P-device: has no netdev
		case cur < 0:
		case key == "type":
			list[cur].Type = value
		case key == "ssid":
			list[cur].SSID = value
		case key == "channel":
			if m := freqRe.FindStringSubmatch(value); m != nil {
				list[cur].Freq, _ = strconv.Atoi(m[1])
			}
		}
	}
	return list
}

// ParseCapability parses `iw phy <phy> info`.
func ParseCapability(text string) Capability {
	var c Capability
	var combos []string
	section := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if m := apFreqRe.FindStringSubmatch(line); m != nil {
			flags := m[2]
			if !strings.Contains(flags, "disabled") && !strings.Contains(flags, "no IR") && !strings.Contains(flags, "radar detection") {
				f, _ := strconv.Atoi(m[1])
				c.APFreqs = append(c.APFreqs, f)
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "Supported interface modes"):
			section = "modes"
		case strings.HasPrefix(line, "valid interface combinations"):
			section = "combos"
		case section == "modes" && strings.HasPrefix(line, "* "):
			c.AP = c.AP || line == "* AP"
		case section == "combos" && strings.HasPrefix(line, "* #{"):
			combos = append(combos, line)
		case section == "combos" && len(combos) > 0 && (strings.HasPrefix(line, "total") || strings.HasPrefix(line, "#") || strings.HasSuffix(combos[len(combos)-1], ",")):
			combos[len(combos)-1] += " " + line
		case line != "":
			section = ""
		}
	}
	best := 0
	for _, combo := range combos {
		if ch, ok := apPlusStation(combo); ok && ch > best {
			best = ch
		}
	}
	c.Concurrent = c.AP && best > 0
	c.SameChannel = best <= 1
	return c
}

// apPlusStation reports whether one combination admits an AP and a managed
// interface at once, and on how many channels.
func apPlusStation(combo string) (channels int, ok bool) {
	total := totalRe.FindStringSubmatch(combo)
	if total == nil {
		return 0, false
	}
	if n, _ := strconv.Atoi(total[1]); n < 2 {
		return 0, false
	}
	channels = 1
	if m := channelRe.FindStringSubmatch(combo); m != nil {
		channels, _ = strconv.Atoi(m[1])
	}
	var ap, sta []int
	var limits []int
	for i, g := range groupRe.FindAllStringSubmatch(combo, -1) {
		n, _ := strconv.Atoi(g[2])
		limits = append(limits, n)
		types := strings.Split(g[1], ",")
		for j := range types {
			types[j] = strings.TrimSpace(types[j])
		}
		if slices.Contains(types, "AP") {
			ap = append(ap, i)
		}
		if slices.Contains(types, "managed") {
			sta = append(sta, i)
		}
	}
	for _, a := range ap {
		for _, s := range sta {
			if (a != s && limits[a] > 0 && limits[s] > 0) || limits[a] >= 2 {
				return channels, true
			}
		}
	}
	return 0, false
}

// ChannelOf converts a frequency to (band, channel). band is "bg", "a" or "".
func ChannelOf(freq int) (string, int) {
	switch {
	case freq == 2484:
		return "bg", 14
	case freq >= 2412 && freq <= 2472:
		return "bg", (freq - 2407) / 5
	case freq >= 5160 && freq <= 5885:
		return "a", (freq - 5000) / 5
	}
	return "", 0
}
