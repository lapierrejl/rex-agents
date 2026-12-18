package cli_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/service"
)

// spyMgr records whether the service lock was held at Stop and Status, and
// can fail Uninstall and Status.
type spyMgr struct {
	*fakeMgr
	heldAt       map[string]bool
	uninstallErr error
	statusErr    error
}

func (s *spyMgr) Stop(ctx context.Context) error {
	s.heldAt["stop"] = s.locked
	return s.fakeMgr.Stop(ctx)
}

func (s *spyMgr) Status(ctx context.Context) (string, error) {
	s.heldAt["status"] = s.locked
	if s.statusErr != nil {
		return "", s.statusErr
	}
	return s.fakeMgr.Status(ctx)
}

func (s *spyMgr) Uninstall(ctx context.Context) error {
	if s.uninstallErr != nil {
		return s.uninstallErr
	}
	return s.fakeMgr.Uninstall(ctx)
}

func spyEnv(m *fakeMgr, onPath map[string]string) (*spyMgr, app.WatcherService) {
	s := &spyMgr{fakeMgr: m, heldAt: map[string]bool{}}
	env := svcEnv(m, onPath)
	env.Manager = func(service.Spec, string) (service.Manager, error) { return s, nil }
	return s, env
}

// runQuiet runs a service verb as the rex-agents root does: no usage and no
// error text printed on failure, so out is only what the verb wrote.
func runQuiet(env app.WatcherService, args ...string) (string, error) {
	c := cli.ServiceCmd(env)
	c.SilenceUsage, c.SilenceErrors = true, true
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), err
}

func TestServiceVerbsPrintExactly(t *testing.T) {
	m := &fakeMgr{}
	_, env := spyEnv(m, map[string]string{"rex-agents": "/s/ra", "rex": "/bin/rex"})
	steps := []struct {
		args []string
		want string
	}{
		{[]string{"install"}, "program: /s/ra (found on PATH)\nrex: /bin/rex\nunit: /units/x\n"},
		{[]string{"restart"}, "not running; left stopped: /units/x\n"},
		{[]string{"start"}, "started\n"},
		{[]string{"start"}, "already running\n"},
		{[]string{"status"}, "running\n"},
		{[]string{"restart"}, "restarted: /units/x\n"},
		{[]string{"stop"}, "stopped: /units/x\n"},
		{[]string{"uninstall"}, "removed: /units/x\n"},
	}
	for _, s := range steps {
		out, err := runQuiet(env, s.args...)
		if err != nil || out != s.want {
			t.Fatalf("%v: %v\ngot  %q\nwant %q", s.args, err, out, s.want)
		}
	}
	for _, tc := range []struct {
		onPath map[string]string
		flag   []string
		want   string
	}{
		{map[string]string{"rex": "/bin/rex"}, nil, "program: /versioned/rex-agents (this executable; rex-agents is not on PATH)\nrex: /bin/rex\nunit: /units/x\n"},
		{map[string]string{"rex-agents": "/s/ra", "rex": "/bin/rex"}, []string{"--program", "/opt/ra"}, "program: /opt/ra (--program)\nrex: /bin/rex\nunit: /units/x\n"},
	} {
		out, err := runQuiet(svcEnv(&fakeMgr{}, tc.onPath), append([]string{"install"}, tc.flag...)...)
		if err != nil || out != tc.want {
			t.Fatalf("%v\ngot  %q\nwant %q", err, out, tc.want)
		}
	}
}

func TestServiceStatusWithNothingInstalled(t *testing.T) {
	m := &fakeMgr{}
	spy, env := spyEnv(m, nil)
	out, err := runQuiet(env, "status", "--json")
	var x *cli.ExitError
	if !errors.As(err, &x) || x.Code != cli.ExitFailed || x.Msg != "" {
		t.Fatalf("err %v", err)
	}
	if want := "{\n  \"installed\": false,\n  \"status\": \"not installed\",\n  \"unit\": \"/units/x\"\n}\n"; out != want {
		t.Fatalf("got %q want %q", out, want)
	}
	if spy.heldAt["status"] || m.unlocked != 0 {
		t.Fatal("status must not take the service lock")
	}
}

func TestServiceVerbsOnNothingInstalledFailWithTheManagersMessage(t *testing.T) {
	for _, verb := range []string{"start", "stop", "restart"} {
		m := &fakeMgr{}
		_, env := spyEnv(m, nil)
		out, err := runQuiet(env, verb)
		var x *cli.ExitError
		if !errors.As(err, &x) || x.Code != cli.ExitFailed || x.Msg != service.ErrNotInstalled.Error() || out != "" {
			t.Fatalf("%s: %v %q", verb, err, out)
		}
		if m.locked || m.unlocked != 1 {
			t.Fatalf("%s: lock held %v, released %d times", verb, m.locked, m.unlocked)
		}
	}
}

func TestServiceManagerErrorsPassThrough(t *testing.T) {
	m := &fakeMgr{installed: true}
	spy, env := spyEnv(m, nil)
	spy.uninstallErr, spy.statusErr = errors.New("launchctl failed"), errors.New("systemctl failed")
	for verb, want := range map[string]string{"uninstall": "launchctl failed", "status": "systemctl failed"} {
		_, err := runQuiet(env, verb)
		var x *cli.ExitError
		if err == nil || errors.As(err, &x) || err.Error() != want {
			t.Fatalf("%s: %v", verb, err)
		}
	}
}

func TestServiceStartAndStopHoldTheLock(t *testing.T) {
	m := &fakeMgr{installed: true}
	spy, env := spyEnv(m, nil)
	for _, verb := range []string{"start", "stop"} {
		if _, err := runQuiet(env, verb); err != nil {
			t.Fatal(verb, err)
		}
	}
	if !m.heldAtCall[0] || !spy.heldAt["stop"] || m.locked || m.unlocked != 2 {
		t.Fatalf("start held %v, stop held %v, released %d, still held %v", m.heldAtCall, spy.heldAt["stop"], m.unlocked, m.locked)
	}
}

func TestEnsureStartedWarnsExactly(t *testing.T) {
	notInstalled := "rex-agents: the watcher service is not installed, so nothing delivers this until it runs; run `rex-agents service install`\n"
	for _, tc := range []struct {
		name  string
		setup func(m *fakeMgr, env *app.WatcherService)
		want  string
	}{
		{"not installed", func(*fakeMgr, *app.WatcherService) {}, notInstalled},
		{"stopped", func(m *fakeMgr, _ *app.WatcherService) { m.installed = true }, ""},
		{"running", func(m *fakeMgr, _ *app.WatcherService) { m.installed, m.running = true, true }, ""},
		{"no manager", func(_ *fakeMgr, env *app.WatcherService) {
			env.Manager = func(service.Spec, string) (service.Manager, error) { return nil, errors.New("no manager") }
		}, "rex-agents: the watcher service did not start: no manager\n"},
		{"no config", func(_ *fakeMgr, env *app.WatcherService) {
			env.Config = func() (config.Config, error) { return config.Config{}, errors.New("bad toml") }
		}, "rex-agents: the watcher service did not start: bad toml\n"},
		{"lock timeout", func(m *fakeMgr, env *app.WatcherService) {
			m.installed = true
			env.Config = func() (config.Config, error) {
				c := config.Defaults()
				c.Paths.StateDir = "/state"
				c.Service.LockTimeout = config.Duration(time.Millisecond)
				return c, nil
			}
			env.Lock = func(ctx context.Context, _ string, _ time.Duration) (func(), error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
		}, "rex-agents: the watcher service did not start: context deadline exceeded\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &fakeMgr{}
			env := svcEnv(m, nil)
			tc.setup(m, &env)
			var warn bytes.Buffer
			cli.EnsureWatcher(env)(context.Background(), &warn)
			if warn.String() != tc.want {
				t.Fatalf("got %q want %q", warn.String(), tc.want)
			}
		})
	}
}
