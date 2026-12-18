package service

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"howett.net/plist"
)

// launchd manages a LaunchAgent in the user's GUI domain.
type launchd struct {
	label, dir string
	// legacy is the plist an earlier install left where launchd loads it at login.
	legacy string
	uid    int
	run    Runner
	// unload is how many times to look for the job gone, pausing poll between.
	unload int
	poll   time.Duration
	sleep  func(time.Duration)
}

func newLaunchd(s Spec, home string, uid int, run Runner) *launchd {
	l := &launchd{label: s.Label, dir: s.Dir, uid: uid, run: run, poll: s.Poll, sleep: time.Sleep}
	if legacy := filepath.Join(home, "Library", "LaunchAgents", s.Label+".plist"); legacy != l.UnitPath() {
		l.legacy = legacy
	}
	if s.Poll > 0 {
		l.unload = int(s.UnloadTimeout/s.Poll) + 1
	}
	return l
}

func (l *launchd) UnitPath() string { return filepath.Join(l.dir, l.label+".plist") }
func (l *launchd) domain() string   { return "gui/" + strconv.Itoa(l.uid) }
func (l *launchd) target() string   { return l.domain() + "/" + l.label }

// notFoundExit is launchctl's status for a job it does not have.
const notFoundExit = 113

// loaded asks launchd about the job. A job launchd does not have is (_, false,
// nil); a query that failed some other way is an error, never "absent".
func (l *launchd) loaded(ctx context.Context) ([]byte, bool, error) {
	out, err := l.run.Run(ctx, "launchctl", "print", l.target())
	if err == nil {
		return out, true, nil
	}
	if code, ok := exitCode(err); ok && code == notFoundExit {
		return out, false, nil
	}
	return out, false, fmt.Errorf("asking launchd about %s: %w", l.label, err)
}

// Install writes the plist and leaves a stopped job unloaded. A loaded job is
// replaced only when the plist changed. The plist is written only once the old
// job is gone, so a file equal to the new unit beside a loaded job means that
// job was loaded from it; a failed step leaves the state that the retry acts on.
func (l *launchd) Install(ctx context.Context, u Unit) error {
	data, err := renderPlist(l.label, u)
	if err != nil {
		return err
	}
	old, err := readIfExists(l.UnitPath())
	if err != nil {
		return err
	}
	wasLoaded, err := l.dropLegacy(ctx)
	if err != nil {
		return err
	}
	if !wasLoaded {
		if sameBytes(old, data) {
			return nil
		}
		if _, wasLoaded, err = l.loaded(ctx); err != nil {
			return err
		}
		if wasLoaded {
			if err := l.bootout(ctx); err != nil {
				return err
			}
		}
	}
	if err := WriteFile(l.UnitPath(), data); err != nil {
		return err
	}
	if !wasLoaded {
		return nil
	}
	_, err = l.run.Run(ctx, "launchctl", "bootstrap", l.domain(), l.UnitPath())
	return err
}

// dropLegacy removes the plist an earlier install put in ~/Library/LaunchAgents,
// which launchd would load, and so start, at every login. It reports whether a
// job was loaded and is now gone.
func (l *launchd) dropLegacy(ctx context.Context) (bool, error) {
	if l.legacy == "" {
		return false, nil
	}
	if ok, err := exists(l.legacy); err != nil || !ok {
		return false, err
	}
	_, loaded, err := l.loaded(ctx)
	if err != nil {
		return false, err
	}
	if loaded {
		if err := l.bootout(ctx); err != nil {
			return false, err
		}
	}
	return loaded, removeIfExists(l.legacy)
}

// State reads the plist and what launchd has loaded. A job loaded without a
// process (launchd is throttling a restart) is not running.
func (l *launchd) State(ctx context.Context) (State, error) {
	if ok, err := exists(l.UnitPath()); err != nil || !ok {
		return NotInstalled, err
	}
	out, ok, err := l.loaded(ctx)
	if err != nil || !ok || !pidLine.Match(out) {
		return Stopped, err
	}
	return Running, nil
}

// Start loads the job: KeepAlive starts it as it loads. A job already loaded
// without a process is kicked.
func (l *launchd) Start(ctx context.Context) error {
	if ok, err := exists(l.UnitPath()); err != nil || !ok {
		return orNotInstalled(err)
	}
	out, ok, err := l.loaded(ctx)
	if err != nil {
		return err
	}
	switch {
	case ok && pidLine.Match(out):
		return nil
	case ok:
		_, err = l.run.Run(ctx, "launchctl", "kickstart", l.target())
	default:
		_, err = l.run.Run(ctx, "launchctl", "bootstrap", l.domain(), l.UnitPath())
	}
	return err
}

// Stop unloads the job: a stopped KeepAlive job would be restarted, an
// unloaded one is not.
func (l *launchd) Stop(ctx context.Context) error {
	if ok, err := exists(l.UnitPath()); err != nil || !ok {
		return orNotInstalled(err)
	}
	_, ok, err := l.loaded(ctx)
	if err != nil || !ok {
		return err
	}
	return l.bootout(ctx)
}

// bootout unloads the job and waits for launchd to forget it: bootstrapping
// while it is still going fails with an I/O error.
func (l *launchd) bootout(ctx context.Context) error {
	if _, err := l.run.Run(ctx, "launchctl", "bootout", l.target()); err != nil {
		return err
	}
	for i := 0; i < l.unload; i++ {
		_, ok, err := l.loaded(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		l.sleep(l.poll)
	}
	return fmt.Errorf("launchd still has %s loaded after bootout", l.label)
}

func (l *launchd) Restart(ctx context.Context) (bool, error) {
	st, err := l.State(ctx)
	if err != nil {
		return false, err
	}
	switch st {
	case NotInstalled:
		return false, ErrNotInstalled
	case Stopped:
		return false, nil
	}
	_, err = l.run.Run(ctx, "launchctl", "kickstart", "-k", l.target())
	return err == nil, err
}

func (l *launchd) Uninstall(ctx context.Context) error {
	if _, err := l.dropLegacy(ctx); err != nil {
		return err
	}
	_, ok, err := l.loaded(ctx)
	if err != nil {
		return err
	}
	if ok {
		if err := l.bootout(ctx); err != nil {
			return err
		}
	}
	return removeIfExists(l.UnitPath())
}

var pidLine = regexp.MustCompile(`(?m)^\s*pid = (\d+)`)

func (l *launchd) Status(ctx context.Context) (string, error) {
	if ok, err := exists(l.UnitPath()); err != nil || !ok {
		return "not installed", orNotInstalled(err)
	}
	out, ok, err := l.loaded(ctx)
	if err != nil {
		return "", err
	}
	if !ok {
		return "installed, stopped: " + l.UnitPath(), nil
	}
	if m := pidLine.FindSubmatch(out); m != nil {
		return fmt.Sprintf("running, pid %s: %s", m[1], l.UnitPath()), nil
	}
	return "installed, stopped (loaded without a process): " + l.UnitPath(), nil
}

// agentPlist is the LaunchAgent: kept alive once loaded, and loaded only by Start.
type agentPlist struct {
	Label            string            `plist:"Label"`
	ProgramArguments []string          `plist:"ProgramArguments"`
	Environment      map[string]string `plist:"EnvironmentVariables,omitempty"`
	RunAtLoad        bool              `plist:"RunAtLoad"`
	KeepAlive        bool              `plist:"KeepAlive"`
	ExitTimeOut      int               `plist:"ExitTimeOut"`
	StdoutPath       string            `plist:"StandardOutPath,omitempty"`
	StderrPath       string            `plist:"StandardErrorPath,omitempty"`
}

func renderPlist(label string, u Unit) ([]byte, error) {
	return plist.MarshalIndent(agentPlist{
		Label: label, ProgramArguments: append([]string{u.Program}, u.Args...), Environment: u.Env,
		RunAtLoad: true, KeepAlive: true, ExitTimeOut: seconds(u.StopTimeout),
		StdoutPath: u.LogPath, StderrPath: u.LogPath,
	}, plist.XMLFormat, "\t")
}
