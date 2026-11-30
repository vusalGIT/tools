// hotspothc is the GTK4 desktop app. It must run as a normal user.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"hotspothc/internal/hotspot"
	"hotspothc/internal/settings"
	"hotspothc/internal/ui"
)

// command is the terminal equivalent of the Start/Stop button.
func command(start bool) error {
	m := hotspot.New(func(s string) { fmt.Println(s) })
	if !start {
		return m.Stop()
	}
	path, err := settings.Path()
	if err != nil {
		return err
	}
	prefs, err := settings.Load(path)
	if err != nil {
		return err
	}
	err = m.Start(prefs.Config)
	if errors.Is(err, hotspot.ErrNeedsConsent) {
		return m.StartConcurrent(prefs.Config, 0)
	}
	return err
}

func main() {
	check := flag.Bool("check", false, "print interfaces and hotspot status, change nothing")
	start := flag.Bool("start", false, "start the hotspot with the saved settings")
	stop := flag.Bool("stop", false, "stop the hotspot and clean up")
	flag.Parse()
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "Hotspothc root ilə işlədilməməlidir; lazım olanda icazə özü istənilir.")
		os.Exit(1)
	}
	if *start || *stop {
		if err := command(*start); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *check {
		m := hotspot.New(func(s string) { fmt.Println(s) })
		list, err := m.Interfaces()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for _, i := range list {
			fmt.Printf("%s (%s, %s) ssid=%q freq=%d\n", i.Name, i.Phy, i.Type, i.SSID, i.Freq)
		}
		st, err := m.Status()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("hotspot active=%v stale=%v\n", st.Active, st.Stale)
		if !st.Active && !st.Stale {
			// What Start would do with default settings; reads only.
			plan, err := m.Preview(hotspot.Config{Share: true, Band: "auto"})
			if err != nil {
				fmt.Println(err)
			} else {
				fmt.Println(plan.Summary())
			}
		}
		return
	}
	os.Exit(ui.Run())
}
