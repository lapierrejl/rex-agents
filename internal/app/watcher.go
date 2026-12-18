package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/lock"
	"github.com/lapierrejl/rex-agents/internal/paths"
	"github.com/lapierrejl/rex-agents/internal/service"
)

// WatcherService runs the watcher as a per-user service. Its fields are what
// it reads from the machine, so tests need neither a service manager nor a
// real PATH.
type WatcherService struct {
	Config func() (config.Config, error)
	// Manager builds the service manager for a spec and home directory.
	Manager    func(service.Spec, string) (service.Manager, error)
	LookPath   func(string) (string, error)
	Executable func() (string, error)
	Environ    func() []string
	Getenv     func(string) string
	Home       func() (string, error)
	MkdirAll   func(string, os.FileMode) error
	// Lock takes the cross-process service lock under the state directory and
	// returns its release.
	Lock func(ctx context.Context, state string, poll time.Duration) (func(), error)
}

// OSWatcherService is the real machine.
func OSWatcherService() WatcherService {
	return WatcherService{
		Config:     func() (config.Config, error) { return config.Load(config.OSEnv()) },
		Manager:    service.New,
		LookPath:   exec.LookPath,
		Executable: os.Executable,
		Environ:    os.Environ,
		Getenv:     os.Getenv,
		Home:       os.UserHomeDir,
		MkdirAll:   os.MkdirAll,
		Lock: func(ctx context.Context, state string, poll time.Duration) (func(), error) {
			return lock.Files{Dir: filepath.Join(state, "locks"), Poll: poll}.Lock(ctx, "service")
		},
	}
}

// ProgramName is the command the service runs, looked up on PATH.
const ProgramName = "rex-agents"

// ProgramSource says where Install found the program the unit runs.
type ProgramSource int

const (
	ProgramFromFlag   ProgramSource = iota // --program
	ProgramOnPath                          // ProgramName found on PATH
	ProgramExecutable                      // this executable: ProgramName is not on PATH
)

// Installed is what Install wrote.
type Installed struct {
	Program string
	Source  ProgramSource
	// Rex is rex.binary as an absolute path, as the unit carries it.
	Rex  string
	Unit string
}

// StartOutcome is what a start found. With an error it means nothing.
type StartOutcome int

const (
	WatcherAbsent  StartOutcome = iota // not installed: nothing was started
	WatcherRunning                     // already running
	WatcherStarted                     // was stopped, and is now started
)

// WatcherStatus is the service manager's one-line description.
type WatcherStatus struct {
	Installed bool
	Text      string
	Unit      string
}

// passedEnv is the variables copied into the unit and the menus, which do not
// run with a shell's environment: the configuration's own and the XDG roots
// that locate the config file and the state.
func passedEnv(environ []string) map[string]string {
	out := config.PrefixedEnv(environ)
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && (k == "XDG_CONFIG_HOME" || k == "XDG_STATE_HOME") {
			out[k] = v
		}
	}
	return out
}

// pickProgram is the program flag, else rex-agents as found on PATH (a version
// manager's shim survives upgrades; its target does not), else this executable.
func pickProgram(flag string, lookPath func(string) (string, error), executable func() (string, error)) (string, ProgramSource, error) {
	if flag != "" {
		p, err := filepath.Abs(flag)
		return p, ProgramFromFlag, err
	}
	if p, err := lookPath(ProgramName); err == nil {
		p, err = filepath.Abs(p)
		return p, ProgramOnPath, err
	}
	p, err := executable()
	if err != nil {
		return "", 0, err
	}
	p, err = filepath.Abs(p)
	return p, ProgramExecutable, err
}

// findRex is rex.binary as an absolute path, for a program that will not have
// this one's PATH.
func findRex(cfg config.Config, lookPath func(string) (string, error)) (string, error) {
	p, err := lookPath(cfg.Rex.Binary)
	if err != nil {
		return "", fmt.Errorf("rex.binary %q: %w", cfg.Rex.Binary, err)
	}
	return filepath.Abs(p)
}

func (e WatcherService) manager(cfg config.Config) (service.Manager, error) {
	home, err := e.Home()
	if err != nil {
		return nil, err
	}
	return e.Manager(service.Spec{
		Label: cfg.Service.Label, Dir: paths.ExpandHome(cfg.Service.UnitDir, home),
		UnloadTimeout: cfg.Service.UnloadTimeout.Std(), Poll: cfg.Timing.Poll.Std(),
	}, home)
}

// Install writes the unit without starting it. program is the caller's
// choice of what the unit runs; empty picks one.
func (e WatcherService) Install(ctx context.Context, program string) (Installed, error) {
	var res Installed
	err := e.mutate(ctx, func(cfg config.Config, m service.Manager, state string) error {
		prog, src, err := pickProgram(program, e.LookPath, e.Executable)
		if err != nil {
			return err
		}
		rexBin, err := findRex(cfg, e.LookPath)
		if err != nil {
			return err
		}
		unitEnv := passedEnv(e.Environ())
		unitEnv["REX_AGENTS_REX_BINARY"] = rexBin
		u := service.Unit{
			Program: prog, Args: []string{"watch"}, Env: unitEnv,
			StopTimeout: cfg.Timing.ShutdownGrace.Std() + cfg.Service.StopMargin.Std(),
			LogPath:     logPath(state),
			After:       cfg.Service.After, Wants: cfg.Service.Wants,
			RestartDelay: cfg.Service.RestartDelay.Std(), StartLimitInterval: cfg.Service.StartLimitInterval.Std(),
		}
		if err := service.RotateLog(u.LogPath, cfg.Service.LogMaxBytes); err != nil {
			return err
		}
		if err := m.Install(ctx, u); err != nil {
			return err
		}
		res = Installed{Program: prog, Source: src, Rex: rexBin, Unit: m.UnitPath()}
		return nil
	})
	return res, err
}

// Restart restarts a running watcher onto the current binary and says
// whether it did; a stopped one stays stopped. Not installed is
// service.ErrNotInstalled.
func (e WatcherService) Restart(ctx context.Context) (restarted bool, unit string, err error) {
	err = e.mutate(ctx, func(cfg config.Config, m service.Manager, state string) error {
		if err := service.RotateLog(logPath(state), cfg.Service.LogMaxBytes); err != nil {
			return err
		}
		unit = m.UnitPath()
		restarted, err = m.Restart(ctx)
		return err
	})
	return restarted, unit, err
}

// Start is the one way the watcher is started: `service start` and every
// command that creates work for it come through here.
func (e WatcherService) Start(ctx context.Context) (StartOutcome, error) {
	res := WatcherRunning
	err := e.mutate(ctx, func(_ config.Config, m service.Manager, _ string) error {
		st, err := m.State(ctx)
		if err != nil {
			return err
		}
		switch st {
		case service.NotInstalled:
			res = WatcherAbsent
		case service.Stopped:
			if err := m.Start(ctx); err != nil {
				return err
			}
			res = WatcherStarted
		}
		return nil
	})
	return res, err
}

// EnsureStarted is Start for a command that just left the watcher work,
// waiting at most service.lock_timeout for the lock and the service manager
// calls. The caller treats an error as a warning: the work is stored either
// way and waits for the watcher.
func (e WatcherService) EnsureStarted(ctx context.Context) (StartOutcome, error) {
	cfg, err := e.Config()
	if err != nil {
		return WatcherRunning, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Service.LockTimeout.Std())
	defer cancel()
	return e.Start(ctx)
}

// Stop stops the watcher until the next start; the unit stays installed. Not
// installed is service.ErrNotInstalled.
func (e WatcherService) Stop(ctx context.Context) (unit string, err error) {
	err = e.mutate(ctx, func(_ config.Config, m service.Manager, _ string) error {
		unit = m.UnitPath()
		return m.Stop(ctx)
	})
	return unit, err
}

// Uninstall stops and removes the watcher service.
func (e WatcherService) Uninstall(ctx context.Context) (unit string, err error) {
	err = e.mutate(ctx, func(_ config.Config, m service.Manager, _ string) error {
		unit = m.UnitPath()
		return m.Uninstall(ctx)
	})
	return unit, err
}

// Status asks the service manager, without the service lock: reading does
// not change what is loaded.
func (e WatcherService) Status(ctx context.Context) (WatcherStatus, error) {
	m, err := e.configured()
	if err != nil {
		return WatcherStatus{}, err
	}
	text, err := m.Status(ctx)
	installed := !errors.Is(err, service.ErrNotInstalled)
	if err != nil && installed {
		return WatcherStatus{}, err
	}
	return WatcherStatus{Installed: installed, Text: text, Unit: m.UnitPath()}, nil
}

// State says whether the watcher is installed and running, without the
// service lock, as Status.
func (e WatcherService) State(ctx context.Context) (service.State, error) {
	m, err := e.configured()
	if err != nil {
		return service.NotInstalled, err
	}
	return m.State(ctx)
}

// configured is the service manager for the config as it is now.
func (e WatcherService) configured() (service.Manager, error) {
	cfg, err := e.Config()
	if err != nil {
		return nil, err
	}
	return e.manager(cfg)
}

// logPath is the watcher's log where the service manager has no journal.
func logPath(state string) string { return filepath.Join(state, "watch.log") }

// mutate runs fn holding the service lock: install, start, stop, restart and uninstall
// each change what is loaded and must not interleave, in this process or another.
func (e WatcherService) mutate(ctx context.Context, fn func(config.Config, service.Manager, string) error) error {
	cfg, err := e.Config()
	if err != nil {
		return err
	}
	state, err := paths.StateDir(e.Getenv, cfg.Paths.StateDir)
	if err != nil {
		return err
	}
	if err := e.MkdirAll(state, 0o755); err != nil {
		return err
	}
	release, err := e.Lock(ctx, state, cfg.Timing.LockRetry.Std())
	if err != nil {
		return err
	}
	defer release()
	m, err := e.manager(cfg)
	if err != nil {
		return err
	}
	return fn(cfg, m, state)
}
