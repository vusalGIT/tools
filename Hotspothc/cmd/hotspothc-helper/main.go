// hotspothc-helper is the privileged part of Hotspothc, run through pkexec by
// the app (and by its own watcher and boot-cleanup units).
//
//	up|down                    firewall rules for a NetworkManager hotspot
//	ap-start                   AP+STA hotspot; request is JSON on stdin
//	ap-stop                    remove it
//	ap-watch                   stop it when the Wi-Fi link is lost or moves
//	boot-cleanup               remove rules left over from before a reboot
//	limit-watch IFACE          enforce the client limit on a NetworkManager hotspot
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"syscall"

	"hotspothc/internal/apsta"
	"hotspothc/internal/helper"
)

// lock allows one change at a time. It is released when the process exits.
func lock() error {
	f, err := os.OpenFile("/run/hotspothc.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) // f stays open on purpose
}

// callerGroup is the primary group of the user who ran pkexec (0 if unknown),
// so that user can read, but not alter, the traffic history.
func callerGroup() int {
	u, err := user.LookupId(os.Getenv("PKEXEC_UID"))
	if err != nil {
		return 0
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return 0
	}
	return gid
}

// protect lets a change and its rollback finish.
func protect() {
	signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGPIPE)
}

func run(args []string, stdin io.Reader) error {
	if os.Geteuid() != 0 {
		return errors.New("must run as root (through pkexec)")
	}
	if len(args) == 0 {
		return errors.New("usage: hotspothc-helper up|down|ap-start|ap-stop|ap-watch|boot-cleanup")
	}
	cmd, rest := args[0], args[1:]
	if cmd != "up" && cmd != "limit-watch" && len(rest) != 0 {
		return fmt.Errorf("%s takes no arguments", cmd)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	h, ap := helper.New(), apsta.New(self)
	h.Self = self
	ap.Group = callerGroup()
	if cmd == "limit-watch" {
		if len(rest) != 1 {
			return errors.New("limit-watch takes one interface")
		}
		return h.EnforceLimit(rest[0]) // holds no lock
	}

	if cmd == "ap-watch" {
		reason := ap.Watch() // holds no lock while watching
		if reason == "" {
			return nil
		}
		fmt.Println(reason)
		if err := lock(); err != nil {
			return err
		}
		protect()
		return ap.Down(true)
	}

	if err := lock(); err != nil {
		return err
	}
	protect()
	switch cmd {
	case "down":
		return h.Down()
	case "up":
		fl := flag.NewFlagSet("up", flag.ContinueOnError)
		iface := fl.String("iface", "", "hotspot interface")
		share := fl.Bool("share", false, "allow forwarding to the internet")
		if err := fl.Parse(rest); err != nil {
			return err
		}
		return h.Up(*iface, *share)
	case "ap-start":
		var req apsta.Request
		dec := json.NewDecoder(io.LimitReader(stdin, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			return fmt.Errorf("reading request: %w", err)
		}
		return ap.Start(req)
	case "ap-stop":
		return ap.Down(false)
	case "boot-cleanup":
		return errors.Join(ap.Down(false), h.Down())
	}
	return fmt.Errorf("unknown command %q", cmd)
}

func main() {
	if err := run(os.Args[1:], os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
