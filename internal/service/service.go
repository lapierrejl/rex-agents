// Package service installs the watcher as a per-user service: a launchd
// LaunchAgent on macOS, a systemd user unit on Linux. The rendering and the
// command sequences are plain code over a Runner, so both are tested on any
// OS; only New is chosen by build tag.
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Unit is what the service runs, independent of the service manager.
type Unit struct {
	Program string
	Args    []string
	Env     map[string]string
	// StopTimeout is how long the manager waits after asking the watcher to
	// stop before it kills it.
	StopTimeout time.Duration
	// LogPath receives stdout and stderr where the manager has no journal.
	LogPath string
	// After and Wants order the unit after, and pull in, other units (the Rex
	// server). RestartDelay is the pause before a restart; StartLimitInterval
	// is systemd's window for counting quick restarts, zero for no limit.
	After, Wants       []string
	RestartDelay       time.Duration
	StartLimitInterval time.Duration
}

// State is whether the watcher service exists and is up.
type State int

const (
	NotInstalled State = iota
	Stopped
	Running
)

// Manager installs, removes and reports on one named service. The service
// starts on demand: nothing here starts it at login or boot, and the manager
// restarts it only after a crash.
type Manager interface {
	// Install writes the unit without starting it. A running service whose
	// unit changed is restarted onto the new one; a stopped one stays stopped.
	// Installing an unchanged unit does nothing.
	Install(ctx context.Context, u Unit) error
	// Start starts an installed service that is not running. A service that
	// is not installed is ErrNotInstalled.
	Start(ctx context.Context) error
	// Stop stops the service until the next Start. A service that is not
	// installed is ErrNotInstalled.
	Stop(ctx context.Context) error
	// State says whether the service is installed and running.
	State(ctx context.Context) (State, error)
	// Uninstall stops and removes it. A service that is not installed is not
	// an error.
	Uninstall(ctx context.Context) error
	// Restart restarts a running service, as after an upgrade replaced the
	// binary behind an unchanged unit, and says whether it did; a stopped one
	// stays stopped. A service that is not installed is ErrNotInstalled.
	Restart(ctx context.Context) (bool, error)
	// Status describes the service in one line. It returns ErrNotInstalled
	// with that description when there is no unit.
	Status(ctx context.Context) (string, error)
	// UnitPath is where the unit file lives.
	UnitPath() string
}

// Spec names the service. Dir is the unit directory.
type Spec struct {
	Label string
	Dir   string
	// UnloadTimeout bounds how long launchd may take to drop a job, polled
	// every Poll.
	UnloadTimeout, Poll time.Duration
}

// RotateLog moves a log larger than max bytes aside to path+".1", replacing the
// last one. The manager reopens the log path each time it starts the watcher.
func RotateLog(path string, max int) error {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && fi.Size() <= int64(max)) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.Rename(path, path+".1")
}

var ErrNotInstalled = errors.New("service is not installed")

// orNotInstalled is err if there is one (the unit could not be looked for),
// else ErrNotInstalled.
func orNotInstalled(err error) error {
	if err != nil {
		return err
	}
	return ErrNotInstalled
}

// Runner runs the service manager's command line tool.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs the real tool. The error carries the tool's output.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	var buf bytes.Buffer
	c := exec.CommandContext(ctx, name, args...)
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Run(); err != nil {
		return buf.Bytes(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(buf.String()))
	}
	return buf.Bytes(), nil
}

// exitCode is the tool's exit status behind err, when it ran and exited.
func exitCode(err error) (int, bool) {
	var e interface{ ExitCode() int }
	if errors.As(err, &e) {
		return e.ExitCode(), true
	}
	return 0, false
}

// seconds rounds a timeout up to whole seconds, at least one.
func seconds(d time.Duration) int {
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		return 1
	}
	return s
}
