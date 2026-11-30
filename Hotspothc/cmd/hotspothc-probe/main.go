// hotspothc-probe is the experimental AP+STA diagnostic. It is installed only
// by "./install.sh --experimental" and has its own PolicyKit action.
//
//	hotspothc-probe -plan -iface wlan0   read-only, no root
//	hotspothc-probe -iface wlan0         runs the probe (root, via pkexec)
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"hotspothc/internal/probe"
	"hotspothc/internal/system"
)

func run() error {
	iface := flag.String("iface", "", "connected Wi-Fi interface")
	planOnly := flag.Bool("plan", false, "only check and describe; change nothing")
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %q", flag.Args())
	}
	p := probe.New(system.Exec{Env: []string{"PATH=/usr/bin"}, Timeout: 20 * time.Second})
	if *planOnly {
		plan, err := p.Preflight(*iface)
		if err != nil {
			return err
		}
		fmt.Println(plan)
		return nil
	}
	if os.Geteuid() != 0 {
		return errors.New("must run as root (through pkexec)")
	}
	// Same lock as the firewall helper.
	lock, err := os.OpenFile("/run/hotspothc.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	ignoreSignals()
	report, err := p.Execute(*iface)
	for _, line := range report {
		fmt.Println(line)
	}
	return err
}

// ignoreSignals lets the rollback finish: an interrupted probe would leave its
// interface behind. SIGKILL and power loss can't be handled; everything is
// under /run, so a reboot clears it.
func ignoreSignals() {
	signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGPIPE)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
