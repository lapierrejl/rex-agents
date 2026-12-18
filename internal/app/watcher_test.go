package app_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/service"
)

// mgr is a service manager in memory. Only State and Start are used by the
// start paths; the rest refuse, so a start that reaches them fails.
type mgr struct {
	state    service.State
	stateErr error
	startErr error
	starts   int
}

func (m *mgr) State(context.Context) (service.State, error) { return m.state, m.stateErr }
func (m *mgr) Start(context.Context) error {
	if m.startErr != nil {
		return m.startErr
	}
	m.starts++
	m.state = service.Running
	return nil
}
func (m *mgr) Install(context.Context, service.Unit) error { return errors.New("not used") }
func (m *mgr) Stop(context.Context) error                  { return errors.New("not used") }
func (m *mgr) Uninstall(context.Context) error             { return errors.New("not used") }
func (m *mgr) Restart(context.Context) (bool, error)       { return false, errors.New("not used") }
func (m *mgr) Status(context.Context) (string, error)      { return "", errors.New("not used") }
func (m *mgr) UnitPath() string                            { return "/units/x" }

func watcherService(m service.Manager) app.WatcherService {
	return app.WatcherService{
		Config: func() (config.Config, error) {
			c := config.Defaults()
			c.Paths.StateDir = "/state"
			return c, nil
		},
		Manager:  func(service.Spec, string) (service.Manager, error) { return m, nil },
		Getenv:   func(string) string { return "" },
		Home:     func() (string, error) { return "/h", nil },
		MkdirAll: func(string, os.FileMode) error { return nil },
		Lock:     func(context.Context, string, time.Duration) (func(), error) { return func() {}, nil },
	}
}

func TestStartAndEnsureStartedOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		state  service.State
		want   app.StartOutcome
		starts int
	}{
		{"not installed", service.NotInstalled, app.WatcherAbsent, 0},
		{"running", service.Running, app.WatcherRunning, 0},
		{"stopped", service.Stopped, app.WatcherStarted, 1},
	} {
		for verb, start := range map[string]func(app.WatcherService) (app.StartOutcome, error){
			"Start":         func(w app.WatcherService) (app.StartOutcome, error) { return w.Start(context.Background()) },
			"EnsureStarted": func(w app.WatcherService) (app.StartOutcome, error) { return w.EnsureStarted(context.Background()) },
		} {
			m := &mgr{state: tc.state}
			got, err := start(watcherService(m))
			if err != nil || got != tc.want || m.starts != tc.starts {
				t.Errorf("%s, %s: outcome %v, err %v, starts %d; want %v, %d starts", verb, tc.name, got, err, m.starts, tc.want, tc.starts)
			}
		}
	}
}

func TestStartErrors(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		setup func(*mgr, *app.WatcherService)
	}{
		{"state", func(m *mgr, _ *app.WatcherService) { m.stateErr = boom }},
		{"start", func(m *mgr, _ *app.WatcherService) { m.state, m.startErr = service.Stopped, boom }},
		{"manager", func(_ *mgr, w *app.WatcherService) {
			w.Manager = func(service.Spec, string) (service.Manager, error) { return nil, boom }
		}},
		{"lock", func(_ *mgr, w *app.WatcherService) {
			w.Lock = func(context.Context, string, time.Duration) (func(), error) { return nil, boom }
		}},
		{"config", func(_ *mgr, w *app.WatcherService) {
			w.Config = func() (config.Config, error) { return config.Config{}, boom }
		}},
	} {
		m := &mgr{}
		w := watcherService(m)
		tc.setup(m, &w)
		if _, err := w.Start(context.Background()); !errors.Is(err, boom) {
			t.Errorf("Start, %s: %v", tc.name, err)
		}
		if _, err := w.EnsureStarted(context.Background()); !errors.Is(err, boom) {
			t.Errorf("EnsureStarted, %s: %v", tc.name, err)
		}
	}
}

func TestEnsureStartedGivesUpOnTheLockAfterTheLockTimeout(t *testing.T) {
	m := &mgr{state: service.Stopped}
	w := watcherService(m)
	w.Config = func() (config.Config, error) {
		c := config.Defaults()
		c.Paths.StateDir = "/state"
		c.Service.LockTimeout = config.Duration(time.Millisecond)
		return c, nil
	}
	w.Lock = func(ctx context.Context, _ string, _ time.Duration) (func(), error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if _, err := w.EnsureStarted(context.Background()); !errors.Is(err, context.DeadlineExceeded) || m.starts != 0 {
		t.Fatalf("err %v, starts %d", err, m.starts)
	}
}
