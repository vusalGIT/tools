// Package system runs external programs. Commands are always argv lists, never
// shell strings, and secrets are passed on stdin only.
package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner executes a program and returns its stdout.
type Runner interface {
	Run(stdin, name string, args ...string) (string, error)
}

// Error is a failed command. It never contains stdin.
type Error struct {
	Name   string
	Code   int
	Output string
}

func (e *Error) Error() string { return e.Name + ": " + e.Output }

// Exec is the real Runner.
type Exec struct {
	Env     []string // nil: inherit the environment
	Timeout time.Duration
}

func (x Exec) Run(stdin, name string, args ...string) (string, error) {
	timeout := x.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	env := x.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(env, "LC_ALL=C") // stable, untranslated output to parse
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		if ctx.Err() != nil {
			msg = "vaxt bitdi (timeout)"
		} else if msg == "" {
			msg = err.Error()
		}
		return out.String(), &Error{Name: name, Code: code, Output: msg}
	}
	return out.String(), nil
}
