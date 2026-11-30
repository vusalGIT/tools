package main

import (
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func TestSignalsDoNotInterrupt(t *testing.T) {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT}
	ignoreSignals()
	defer signal.Reset(append(signals, syscall.SIGPIPE)...)
	for _, s := range signals {
		syscall.Kill(os.Getpid(), s.(syscall.Signal))
	}
	time.Sleep(100 * time.Millisecond) // an unignored signal would end the test here
}
