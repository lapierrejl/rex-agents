package app

import (
	"context"
	"fmt"
	"runtime"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent"
	"github.com/lapierrejl/rex-agents/internal/store"
)

type CheckStatus string

const (
	CheckOK   CheckStatus = "ok"
	CheckWarn CheckStatus = "warn"
	CheckFail CheckStatus = "fail"
)

// CheckResult is one line of doctor's report. Fix is the command or step
// that puts it right, "" when there is nothing to do.
type CheckResult struct {
	Name   string      `json:"name"`
	Status CheckStatus `json:"status"`
	Detail string      `json:"detail"`
	Fix    string      `json:"fix,omitempty"`
	// Connection marks a result about the connection to another machine.
	Connection bool `json:"-"`
}

// Check is one thing doctor looks at. It reads the machine and never changes
// it, and reports a failure as a result, never as an error. It returns one
// result or more, in order.
type Check interface {
	Run(ctx context.Context) []CheckResult
}

// DoctorOutcome is how the run went as a whole.
type DoctorOutcome string

const (
	// DoctorOK: nothing failed and every connection works.
	DoctorOK DoctorOutcome = "ok"
	// DoctorFailed: a check of this machine failed.
	DoctorFailed DoctorOutcome = "failed"
	// DoctorDisconnected: nothing failed, and a connection does not work.
	DoctorDisconnected DoctorOutcome = "disconnected"
)

type DoctorReport struct {
	Results []CheckResult `json:"results"`
	Outcome DoctorOutcome `json:"outcome"`
}

// Doctor loads the config, reports it, builds the checks from it and runs
// them.
type Doctor struct {
	// Version is this command's version, compared with the running watcher's.
	Version string
	Config  func() (config.Config, error)
	// Machine gives the parts the checks read; it is called only once the
	// config has loaded.
	Machine func() (DoctorMachine, error)
}

// DoctorMachine is what the checks may read.
type DoctorMachine struct {
	Backend     backend.Backend
	Directory   remote.Directory
	Service     WatcherService
	WatcherInfo store.WatcherInfoStore
	Client      remote.Client
	SSHAgent    sshagent.Answerer
	// Getenv reads doctor's own environment.
	Getenv func(string) string
}

// checks is the one list of which checks run, in order.
func (m DoctorMachine) checks(cfg config.Config, self store.WatcherInfo) []Check {
	return []Check{
		HostNameCheck{Config: cfg},
		RexCheck{Backend: m.Backend},
		WatcherCheck{Service: m.Service, Info: m.WatcherInfo, Self: self},
		SSHAgentCheck{Socket: m.Getenv("SSH_AUTH_SOCK"), Agent: m.SSHAgent, OS: runtime.GOOS},
		MachinesCheck{Directory: m.Directory, Client: m.Client},
		ClonesCheck{Directory: m.Directory},
		LabelsCheck{Directory: m.Directory},
	}
}

// Run reports a config that does not load as the only result, since every
// other check needs it. An error is a failure to build what the checks read,
// not a check that failed.
func (d Doctor) Run(ctx context.Context) (DoctorReport, error) {
	cfg, err := d.Config()
	if err != nil {
		return report([]CheckResult{{
			Name: "config", Status: CheckFail, Detail: err.Error(),
			Fix: "edit the file the error names; rex-agents config show loads it again",
		}}), nil
	}
	results := configResults(cfg)
	m, err := d.Machine()
	if err != nil {
		return DoctorReport{}, err
	}
	self := store.WatcherInfo{Version: d.Version, ConfigFile: cfg.File, HostName: cfg.Host.Name}
	for _, c := range m.checks(cfg, self) {
		results = append(results, c.Run(ctx)...)
	}
	return report(results), nil
}

// configResults says where the config came from, then warns for each agent
// section it ignored.
func configResults(cfg config.Config) []CheckResult {
	detail := "loaded from " + cfg.File
	if cfg.File == "" {
		detail = "no config file: defaults and REX_AGENTS_* variables"
	}
	results := []CheckResult{{Name: "config", Status: CheckOK, Detail: detail}}
	for _, n := range cfg.IgnoredAgents {
		results = append(results, CheckResult{
			Name: "config", Status: CheckWarn,
			Detail: fmt.Sprintf("agents.%s is not a supported agent and is ignored", n),
			Fix:    fmt.Sprintf("remove [agents.%s] from %s", n, cfg.File),
		})
	}
	return results
}

// report is failed when any result failed, else disconnected when a
// connection is not ok; a warning about this machine alone is ok.
func report(results []CheckResult) DoctorReport {
	r := DoctorReport{Results: results, Outcome: DoctorOK}
	for _, c := range results {
		switch {
		case c.Status == CheckFail:
			r.Outcome = DoctorFailed
			return r
		case c.Connection && c.Status != CheckOK:
			r.Outcome = DoctorDisconnected
		}
	}
	return r
}
