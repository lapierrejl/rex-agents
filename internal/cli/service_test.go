package cli_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/service"
)

type fakeMgr struct {
	installed bool
	running   bool
	// locked is true while the service lock is held; unlocked counts releases.
	locked     bool
	heldAtCall []bool
	unlocked   int
}

func (m *fakeMgr) Install(context.Context, service.Unit) error {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	m.installed = true
	return nil
}
func (m *fakeMgr) Uninstall(context.Context) error {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	m.installed = false
	return nil
}
func (m *fakeMgr) State(context.Context) (service.State, error) {
	switch {
	case !m.installed:
		return service.NotInstalled, nil
	case m.running:
		return service.Running, nil
	}
	return service.Stopped, nil
}
func (m *fakeMgr) Start(context.Context) error {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	m.running = true
	return nil
}
func (m *fakeMgr) Stop(context.Context) error {
	if !m.installed {
		return service.ErrNotInstalled
	}
	m.running = false
	return nil
}
func (m *fakeMgr) Restart(context.Context) (bool, error) {
	m.heldAtCall = append(m.heldAtCall, m.locked)
	if !m.installed {
		return false, service.ErrNotInstalled
	}
	if !m.running {
		return false, nil
	}
	return true, nil
}
func (m *fakeMgr) UnitPath() string { return "/units/x" }
func (m *fakeMgr) Status(context.Context) (string, error) {
	if !m.installed {
		return "not installed", service.ErrNotInstalled
	}
	return "running", nil
}

func svcEnv(m *fakeMgr, onPath map[string]string) app.WatcherService {
	return app.WatcherService{
		Config: func() (config.Config, error) {
			c := config.Defaults()
			c.Paths.StateDir = "/state"
			return c, nil
		},
		Manager: func(service.Spec, string) (service.Manager, error) { return m, nil },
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
		Lock: func(context.Context, string, time.Duration) (func(), error) {
			m.locked = true
			return func() { m.locked = false; m.unlocked++ }, nil
		},
		Home:     func() (string, error) { return "/h", nil },
		MkdirAll: func(string, os.FileMode) error { return nil },
	}
}

func runSvc(env app.WatcherService, args ...string) (string, error) {
	c := cli.ServiceCmd(env)
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), err
}

func TestStatusAndUninstall(t *testing.T) {
	m := &fakeMgr{}
	env := svcEnv(m, map[string]string{"rex-agents": "/s/ra", "rex": "/bin/rex"})
	out, err := runSvc(env, "status")
	var x *cli.ExitError
	if !errors.As(err, &x) || x.Code != cli.ExitFailed || !strings.Contains(out, "not installed") {
		t.Fatalf("not installed: %v %q", err, out)
	}
	if _, err := runSvc(env, "install"); err != nil {
		t.Fatal(err)
	}
	if out, err := runSvc(env, "status", "--json"); err != nil || !strings.Contains(out, `"installed": true`) {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := runSvc(env, "uninstall"); err != nil || m.installed {
		t.Fatalf("%v", err)
	}
}
