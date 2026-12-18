package app_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/service"
	sshfake "github.com/lapierrejl/rex-agents/internal/sshagent/fake"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// docMgr is a service manager that records every call. Only State and Status
// answer; the rest do nothing, so a check that calls them shows in calls.
type docMgr struct {
	mu        sync.Mutex
	state     service.State
	stateErr  error
	status    string
	statusErr error
	calls     []string
}

func (m *docMgr) call(name string) { m.mu.Lock(); m.calls = append(m.calls, name); m.mu.Unlock() }
func (m *docMgr) State(context.Context) (service.State, error) {
	m.call("State")
	return m.state, m.stateErr
}
func (m *docMgr) Status(context.Context) (string, error) {
	m.call("Status")
	if m.state == service.NotInstalled {
		return m.status, service.ErrNotInstalled
	}
	return m.status, m.statusErr
}
func (m *docMgr) Install(context.Context, service.Unit) error { m.call("Install"); return nil }
func (m *docMgr) Start(context.Context) error                 { m.call("Start"); return nil }
func (m *docMgr) Stop(context.Context) error                  { m.call("Stop"); return nil }
func (m *docMgr) Uninstall(context.Context) error             { m.call("Uninstall"); return nil }
func (m *docMgr) Restart(context.Context) (bool, error)       { m.call("Restart"); return false, nil }
func (m *docMgr) UnitPath() string                            { return "/units/x" }

// countingInfo is a watcher status store that counts its Puts.
type countingInfo struct {
	*memory.WatcherInfo
	mu   sync.Mutex
	puts int
}

func (c *countingInfo) Put(ctx context.Context, w store.WatcherInfo) error {
	c.mu.Lock()
	c.puts++
	c.mu.Unlock()
	return c.WatcherInfo.Put(ctx, w)
}

const (
	docVersion = "v1.0.0"
	docFile    = "/cfg/config.toml"
	docHost    = "here"
)

// machine is a healthy machine: the config loads, host.name is set, Rex
// answers, and the watcher runs with this command's version and config.
type machine struct {
	cfg  config.Config
	be   *fake.Fake
	peer *remote.Fake
	mgr  *docMgr
	info *countingInfo
}

func healthy(t *testing.T) *machine {
	t.Helper()
	cfg := config.Defaults()
	cfg.File, cfg.Host.Name = docFile, docHost
	info := &countingInfo{WatcherInfo: memory.NewWatcherInfo()}
	if err := info.WatcherInfo.Put(context.Background(), store.WatcherInfo{Version: docVersion, PID: 7, ConfigFile: docFile, HostName: docHost}); err != nil {
		t.Fatal(err)
	}
	return &machine{
		cfg: cfg, be: fake.New(), peer: &remote.Fake{HostLabels: []string{"other"}},
		mgr:  &docMgr{state: service.Running, status: "installed, running: /units/x"},
		info: info,
	}
}

func (m *machine) doctor() app.Doctor {
	return app.Doctor{
		Version: docVersion,
		Config:  func() (config.Config, error) { return m.cfg, nil },
		Machine: func() (app.DoctorMachine, error) {
			return app.DoctorMachine{
				Backend: m.be, Directory: remote.Directory{Config: m.cfg, Hosts: m.peer, Routes: &remote.MemoryRoutes{}}, Service: watcherService(m.mgr), WatcherInfo: m.info,
				Client:   remote.Client{Peer: m.peer, Timeout: time.Second},
				SSHAgent: &sshfake.Answerer{}, Getenv: func(string) string { return "" },
			}, nil
		},
	}
}

func run(t *testing.T, d app.Doctor) app.DoctorReport {
	t.Helper()
	r, err := d.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func names(r app.DoctorReport) []string {
	var out []string
	for _, c := range r.Results {
		out = append(out, c.Name)
	}
	return out
}

func TestDoctorOnAHealthyMachineRunsEveryCheckInOrderAndChangesNothing(t *testing.T) {
	m := healthy(t)
	r := run(t, m.doctor())
	want := []string{"config", "host-name", "rex", "watcher-service", "watcher-config", "watcher-version", "machine other"}
	if got := names(r); !slices.Equal(got, want) {
		t.Fatalf("checks = %q, want %q", got, want)
	}
	for _, c := range r.Results {
		if c.Status != app.CheckOK {
			t.Errorf("%s = %+v", c.Name, c)
		}
	}
	if r.Outcome != app.DoctorOK {
		t.Errorf("a healthy machine is %s", r.Outcome)
	}
	if r.Results[0].Detail != "loaded from "+docFile {
		t.Errorf("config detail = %q", r.Results[0].Detail)
	}
	for _, c := range m.mgr.calls {
		if c != "State" && c != "Status" {
			t.Errorf("doctor called the service manager's %s", c)
		}
	}
	if m.info.puts != 0 {
		t.Errorf("doctor wrote the watcher status %d times", m.info.puts)
	}
}

func TestDoctorWithNoConfigFileSaysSo(t *testing.T) {
	m := healthy(t)
	m.cfg.File = ""
	r := run(t, m.doctor())
	if c := r.Results[0]; c.Status != app.CheckOK || c.Detail != "no config file: defaults and REX_AGENTS_* variables" {
		t.Fatalf("config = %+v", c)
	}
}

func TestDoctorWarnsForEachIgnoredAgentSection(t *testing.T) {
	m := healthy(t)
	m.cfg.IgnoredAgents = []string{"devin"}
	r := run(t, m.doctor())
	want := app.CheckResult{
		Name: "config", Status: app.CheckWarn, Detail: "agents.devin is not a supported agent and is ignored",
		Fix: "remove [agents.devin] from " + docFile,
	}
	if r.Results[1] != want || r.Outcome != app.DoctorOK {
		t.Fatalf("report = %+v", r)
	}
}

func TestDoctorOutcome(t *testing.T) {
	down := func(m *machine) {
		m.peer.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, remote.ErrUnknownOutcome }
	}
	for _, tc := range []struct {
		name  string
		spoil func(*machine)
		want  app.DoctorOutcome
	}{
		{"a warning about this machine alone", func(m *machine) { m.mgr.state = service.Stopped }, app.DoctorOK},
		{"a connection that does not work", down, app.DoctorDisconnected},
		{"a failed check and a connection that does not work", func(m *machine) {
			down(m)
			m.be.SetPingErr(errors.New("connection refused"))
		}, app.DoctorFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := healthy(t)
			tc.spoil(m)
			if r := run(t, m.doctor()); r.Outcome != tc.want {
				t.Fatalf("outcome = %s, want %s: %+v", r.Outcome, tc.want, r.Results)
			}
		})
	}
}

func TestDoctorReportsOnlyAConfigThatDoesNotLoad(t *testing.T) {
	called := false
	d := app.Doctor{
		Version: docVersion,
		Config:  func() (config.Config, error) { return config.Config{}, errors.New("/cfg/config.toml: line 3: bad key") },
		Machine: func() (app.DoctorMachine, error) { called = true; return app.DoctorMachine{}, nil },
	}
	r := run(t, d)
	want := []app.CheckResult{{
		Name: "config", Status: app.CheckFail, Detail: "/cfg/config.toml: line 3: bad key",
		Fix: "edit the file the error names; rex-agents config show loads it again",
	}}
	if !slices.Equal(r.Results, want) || r.Outcome != app.DoctorFailed {
		t.Fatalf("report = %+v", r)
	}
	if called {
		t.Fatal("Machine was built from a config that did not load")
	}
}

func TestDoctorReturnsAMachineError(t *testing.T) {
	m := healthy(t)
	d := m.doctor()
	boom := errors.New("state dir: no home")
	d.Machine = func() (app.DoctorMachine, error) { return app.DoctorMachine{}, boom }
	if _, err := d.Run(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Run = %v", err)
	}
}
