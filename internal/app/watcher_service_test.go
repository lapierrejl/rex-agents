package app_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/service"
)

// unitMgr is a service manager in memory that records the unit it was given
// and whether the service lock was held at each call that changes it.
type unitMgr struct {
	unit       service.Unit
	spec       service.Spec
	installed  bool
	running    bool
	restarted  bool
	starts     int
	locked     bool
	heldAtCall []bool
	unlocked   int
	lockedDir  string
}

func (m *unitMgr) Install(_ context.Context, u service.Unit) error {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	m.unit, m.installed = u, true
	return nil
}
func (m *unitMgr) Uninstall(context.Context) error {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	m.installed = false
	return nil
}
func (m *unitMgr) State(context.Context) (service.State, error) {
	switch {
	case !m.installed:
		return service.NotInstalled, nil
	case m.running:
		return service.Running, nil
	}
	return service.Stopped, nil
}
func (m *unitMgr) Start(context.Context) error {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	m.starts++
	m.running = true
	return nil
}
func (m *unitMgr) Stop(context.Context) error {
	if !m.installed {
		return service.ErrNotInstalled
	}
	m.running = false
	return nil
}
func (m *unitMgr) Restart(context.Context) (bool, error) {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	if !m.installed {
		return false, service.ErrNotInstalled
	}
	if !m.running {
		return false, nil
	}
	m.restarted = true
	return true, nil
}
func (m *unitMgr) Status(context.Context) (string, error) { return "", errors.New("not used") }
func (m *unitMgr) UnitPath() string                       { return "/units/x" }

// installEnv is a machine with the programs in onPath on its PATH.
func installEnv(m *unitMgr, onPath map[string]string) app.WatcherService {
	return app.WatcherService{
		Config: func() (config.Config, error) {
			c := config.Defaults()
			c.Paths.StateDir = "/state"
			return c, nil
		},
		Manager: func(s service.Spec, _ string) (service.Manager, error) { m.spec = s; return m, nil },
		LookPath: func(n string) (string, error) {
			if p, ok := onPath[n]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		Executable: func() (string, error) { return "/versioned/rex-agents", nil },
		Environ: func() []string {
			return []string{"HOME=/h", "REX_AGENTS_CONFIG=/c.toml", "XDG_STATE_HOME=/xs", "REX_AGENTS_REX_BINARY=stale"}
		},
		Getenv: func(k string) string { return map[string]string{"HOME": "/h", "XDG_STATE_HOME": "/xs"}[k] },
		Lock: func(_ context.Context, state string, _ time.Duration) (func(), error) {
			m.locked, m.lockedDir = true, state
			return func() { m.locked = false; m.unlocked++ }, nil
		},
		Home:     func() (string, error) { return "/h", nil },
		MkdirAll: func(string, os.FileMode) error { return nil },
	}
}

var bothOnPath = map[string]string{"rex-agents": "/s/ra", "rex": "/bin/rex"}

func TestInstallRunsThePathShimWithAnAbsoluteRex(t *testing.T) {
	m := &unitMgr{}
	got, err := installEnv(m, map[string]string{"rex-agents": "/shims/rex-agents", "rex": "/App Support/rex"}).Install(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Program != "/shims/rex-agents" || got.Source != app.ProgramOnPath || m.unit.Program != got.Program {
		t.Fatalf("%+v, unit runs %q", got, m.unit.Program)
	}
	if env := m.unit.Env; env["REX_AGENTS_REX_BINARY"] != "/App Support/rex" || env["REX_AGENTS_CONFIG"] != "/c.toml" || env["XDG_STATE_HOME"] != "/xs" || env["HOME"] != "" {
		t.Fatalf("env %v", env)
	}
	if want := 10 * time.Second; m.unit.StopTimeout != want {
		t.Fatalf("stop timeout %s, want grace+margin %s", m.unit.StopTimeout, want)
	}
	if len(m.unit.Args) != 1 || m.unit.Args[0] != "watch" || m.unit.LogPath != "/state/watch.log" {
		t.Fatalf("%+v", m.unit)
	}
}

func TestInstallFallsBackToThisExecutable(t *testing.T) {
	got, err := installEnv(&unitMgr{}, map[string]string{"rex": "/bin/rex"}).Install(context.Background(), "")
	if err != nil || got.Program != "/versioned/rex-agents" || got.Source != app.ProgramExecutable {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestInstallTakesTheGivenProgramFirst(t *testing.T) {
	got, err := installEnv(&unitMgr{}, bothOnPath).Install(context.Background(), "/opt/ra")
	if err != nil || got.Program != "/opt/ra" || got.Source != app.ProgramFromFlag {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestInstallFailsWhenRexIsNotFound(t *testing.T) {
	m := &unitMgr{}
	if _, err := installEnv(m, map[string]string{"rex-agents": "/s/ra"}).Install(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "rex.binary") || m.installed {
		t.Fatalf("err %v installed %v", err, m.installed)
	}
}

func TestInstallPassesUnitSettingsFromConfig(t *testing.T) {
	m := &unitMgr{}
	if _, err := installEnv(m, bothOnPath).Install(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	d := config.Defaults().Service
	if strings.Join(m.unit.After, " ") != "rex.service rex.socket" || strings.Join(m.unit.Wants, " ") != "rex.service" ||
		m.unit.RestartDelay != d.RestartDelay.Std() || m.unit.StartLimitInterval != d.StartLimitInterval.Std() {
		t.Fatalf("%+v", m.unit)
	}
	if m.spec.UnloadTimeout != d.UnloadTimeout.Std() || m.spec.Poll != config.Defaults().Timing.Poll.Std() {
		t.Fatalf("%+v", m.spec)
	}
}

func TestRestartLeavesAStoppedWatcherStopped(t *testing.T) {
	m := &unitMgr{}
	w := installEnv(m, bothOnPath)
	ctx := context.Background()
	if _, _, err := w.Restart(ctx); !errors.Is(err, service.ErrNotInstalled) {
		t.Fatalf("restart of nothing: %v", err)
	}
	m.installed = true
	if restarted, _, err := w.Restart(ctx); err != nil || restarted || m.restarted {
		t.Fatalf("a stopped watcher must stay stopped: %v %v", restarted, err)
	}
	m.running = true
	if restarted, _, err := w.Restart(ctx); err != nil || !restarted || !m.restarted {
		t.Fatalf("%v %v", restarted, err)
	}
}

func TestStartStartsAStoppedWatcherOnceAndStopLeavesItInstalled(t *testing.T) {
	m := &unitMgr{installed: true}
	w := installEnv(m, nil)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := w.Start(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if m.starts != 1 || !m.running || !m.heldAtCall[0] {
		t.Fatalf("starts %d running %v, lock held %v", m.starts, m.running, m.heldAtCall)
	}
	if _, err := w.Stop(ctx); err != nil || m.running || !m.installed {
		t.Fatalf("%v running %v installed %v", err, m.running, m.installed)
	}
}

func TestInstallRestartAndUninstallRunUnderTheStateDirLock(t *testing.T) {
	m := &unitMgr{running: true}
	w := installEnv(m, bothOnPath)
	ctx := context.Background()
	if _, err := w.Install(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	if len(m.heldAtCall) != 3 || !m.heldAtCall[0] || !m.heldAtCall[1] || !m.heldAtCall[2] {
		t.Fatalf("the manager ran without the lock: %v", m.heldAtCall)
	}
	if m.unlocked != 3 || m.locked {
		t.Fatalf("the lock was not released after each: %d, held %v", m.unlocked, m.locked)
	}
	if m.lockedDir != "/state" {
		t.Fatalf("locked under %q", m.lockedDir)
	}
}

func TestStateDirComesFromTheInjectedEnvironment(t *testing.T) {
	m := &unitMgr{}
	w := installEnv(m, bothOnPath)
	w.Config = func() (config.Config, error) { return config.Defaults(), nil }
	if _, err := w.Install(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if m.lockedDir != "/xs/rex-agents" || m.unit.LogPath != "/xs/rex-agents/watch.log" {
		t.Fatalf("state %q log %q", m.lockedDir, m.unit.LogPath)
	}
}
