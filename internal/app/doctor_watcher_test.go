package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/service"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// brokenInfo is a watcher status that cannot be read.
type brokenInfo struct{ err error }

func (b brokenInfo) Put(context.Context, store.WatcherInfo) error { return b.err }
func (b brokenInfo) Get(context.Context) (store.WatcherInfo, error) {
	return store.WatcherInfo{}, b.err
}

func TestWatcherCheck(t *testing.T) {
	self := store.WatcherInfo{Version: docVersion, ConfigFile: docFile, HostName: docHost}
	recorded := func(w store.WatcherInfo) store.WatcherInfoStore {
		s := memory.NewWatcherInfo()
		if err := s.Put(context.Background(), w); err != nil {
			t.Fatal(err)
		}
		return s
	}
	const running = "installed, running: /units/x"
	runningOK := app.CheckResult{Name: "watcher-service", Status: app.CheckOK, Detail: running}
	for _, tc := range []struct {
		name      string
		state     service.State
		stateErr  error
		statusErr error
		status    string
		info      store.WatcherInfoStore
		want      []app.CheckResult
	}{
		{"running and matching", service.Running, nil, nil, running, recorded(store.WatcherInfo{Version: docVersion, PID: 7, ConfigFile: docFile, HostName: docHost}),
			[]app.CheckResult{
				runningOK,
				{Name: "watcher-config", Status: app.CheckOK, Detail: "the watcher uses /cfg/config.toml and host.name here (pid 7)"},
				{Name: "watcher-version", Status: app.CheckOK, Detail: "the watcher runs v1.0.0, as this command does"},
			}},
		{"not installed", service.NotInstalled, nil, nil, "not installed", memory.NewWatcherInfo(),
			[]app.CheckResult{{Name: "watcher-service", Status: app.CheckFail, Detail: "not installed", Fix: "rex-agents service install, then rex-agents service start"}}},
		{"stopped", service.Stopped, nil, nil, "installed, stopped (loaded without a process): /units/x", memory.NewWatcherInfo(),
			[]app.CheckResult{{Name: "watcher-service", Status: app.CheckWarn, Detail: "installed, stopped (loaded without a process): /units/x", Fix: "rex-agents service start"}}},
		{"running with no status file", service.Running, nil, nil, running, memory.NewWatcherInfo(),
			[]app.CheckResult{
				runningOK,
				{Name: "watcher-config", Status: app.CheckFail, Detail: "watcher config unknown: restart it", Fix: "rex-agents service restart"},
				{Name: "watcher-version", Status: app.CheckFail, Detail: "watcher version unknown: restart it", Fix: "rex-agents service restart"},
			}},
		{"another version", service.Running, nil, nil, running, recorded(store.WatcherInfo{Version: "v0.9.0", PID: 7, ConfigFile: docFile, HostName: docHost}),
			[]app.CheckResult{
				runningOK,
				{Name: "watcher-config", Status: app.CheckOK, Detail: "the watcher uses /cfg/config.toml and host.name here (pid 7)"},
				{Name: "watcher-version", Status: app.CheckFail, Detail: "the watcher runs v0.9.0; this command is v1.0.0", Fix: "rex-agents service restart"},
			}},
		{"another config file and no host.name", service.Running, nil, nil, running, recorded(store.WatcherInfo{Version: docVersion, PID: 7}),
			[]app.CheckResult{
				runningOK,
				{Name: "watcher-config", Status: app.CheckFail, Detail: "the watcher uses no config file, host.name (unset); this command uses /cfg/config.toml, here", Fix: "rex-agents service install, then rex-agents service restart"},
				{Name: "watcher-version", Status: app.CheckOK, Detail: "the watcher runs v1.0.0, as this command does"},
			}},
		{"another host.name alone", service.Running, nil, nil, running, recorded(store.WatcherInfo{Version: docVersion, PID: 7, ConfigFile: docFile, HostName: "there"}),
			[]app.CheckResult{
				runningOK,
				{Name: "watcher-config", Status: app.CheckFail, Detail: "the watcher uses /cfg/config.toml, host.name there; this command uses /cfg/config.toml, here", Fix: "rex-agents service install, then rex-agents service restart"},
				{Name: "watcher-version", Status: app.CheckOK, Detail: "the watcher runs v1.0.0, as this command does"},
			}},
		{"a state error", service.Stopped, errors.New("systemctl: exit status 4"), nil, "", memory.NewWatcherInfo(),
			[]app.CheckResult{{Name: "watcher-service", Status: app.CheckFail, Detail: "systemctl: exit status 4", Fix: "rex-agents service status"}}},
		{"a status error", service.Running, nil, errors.New("systemctl status: exit status 1"), "", memory.NewWatcherInfo(),
			[]app.CheckResult{{Name: "watcher-service", Status: app.CheckFail, Detail: "systemctl status: exit status 1", Fix: "rex-agents service status"}}},
		{"a status file that cannot be read", service.Running, nil, nil, running, brokenInfo{errors.New("watcher.json: bad json")},
			[]app.CheckResult{
				runningOK,
				{Name: "watcher-config", Status: app.CheckFail, Detail: "watcher.json: bad json", Fix: "rex-agents service restart"},
				{Name: "watcher-version", Status: app.CheckFail, Detail: "watcher.json: bad json", Fix: "rex-agents service restart"},
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &docMgr{state: tc.state, stateErr: tc.stateErr, status: tc.status, statusErr: tc.statusErr}
			got := app.WatcherCheck{Service: watcherService(m), Info: tc.info, Self: self}.Run(context.Background())
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}
