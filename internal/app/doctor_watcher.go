package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/service"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// WatcherCheck is the watcher service, and whether the running watcher has
// this command's version, config file and host.name. The comparisons are
// made only while it runs: a stopped watcher has nothing to compare.
type WatcherCheck struct {
	Service WatcherService
	Info    store.WatcherInfoStore
	// Self is this command's version, config file and host.name.
	Self store.WatcherInfo
}

const (
	watcherServiceName = "watcher-service"
	watcherConfigName  = "watcher-config"
	watcherVersionName = "watcher-version"
	fixRestart         = "rex-agents service restart"
)

func (c WatcherCheck) Run(ctx context.Context) []CheckResult {
	failed := func(err error) []CheckResult {
		return []CheckResult{{Name: watcherServiceName, Status: CheckFail, Detail: err.Error(), Fix: "rex-agents service status"}}
	}
	st, err := c.Service.State(ctx)
	if err != nil {
		return failed(err)
	}
	if st == service.NotInstalled {
		return []CheckResult{{
			Name: watcherServiceName, Status: CheckFail, Detail: "not installed",
			Fix: "rex-agents service install, then rex-agents service start",
		}}
	}
	status, err := c.Service.Status(ctx)
	if err != nil {
		return failed(err)
	}
	// After a reboot a healthy machine's watcher is stopped until a command
	// leaves it work, so stopped is only a warning.
	if st != service.Running {
		return []CheckResult{{Name: watcherServiceName, Status: CheckWarn, Detail: status.Text, Fix: "rex-agents service start"}}
	}
	return append([]CheckResult{{Name: watcherServiceName, Status: CheckOK, Detail: status.Text}}, c.compare(ctx)...)
}

func (c WatcherCheck) compare(ctx context.Context) []CheckResult {
	w, err := c.Info.Get(ctx)
	if errors.Is(err, store.ErrNoWatcherInfo) {
		// A watcher that records nothing is older than this command.
		return []CheckResult{
			{Name: watcherConfigName, Status: CheckFail, Detail: "watcher config unknown: restart it", Fix: fixRestart},
			{Name: watcherVersionName, Status: CheckFail, Detail: "watcher version unknown: restart it", Fix: fixRestart},
		}
	}
	if err != nil {
		return []CheckResult{
			{Name: watcherConfigName, Status: CheckFail, Detail: err.Error(), Fix: fixRestart},
			{Name: watcherVersionName, Status: CheckFail, Detail: err.Error(), Fix: fixRestart},
		}
	}
	cfg := CheckResult{
		Name: watcherConfigName, Status: CheckOK,
		Detail: fmt.Sprintf("the watcher uses %s and host.name %s (pid %d)", fileText(w.ConfigFile), nameText(w.HostName), w.PID),
	}
	if w.ConfigFile != c.Self.ConfigFile || w.HostName != c.Self.HostName {
		cfg = CheckResult{
			Name: watcherConfigName, Status: CheckFail,
			Detail: fmt.Sprintf("the watcher uses %s, host.name %s; this command uses %s, %s",
				fileText(w.ConfigFile), nameText(w.HostName), fileText(c.Self.ConfigFile), nameText(c.Self.HostName)),
			// The unit carries the REX_AGENTS_* variables present at install.
			Fix: "rex-agents service install, then rex-agents service restart",
		}
	}
	ver := CheckResult{Name: watcherVersionName, Status: CheckOK, Detail: fmt.Sprintf("the watcher runs %s, as this command does", w.Version)}
	if w.Version != c.Self.Version {
		ver = CheckResult{
			Name: watcherVersionName, Status: CheckFail,
			Detail: fmt.Sprintf("the watcher runs %s; this command is %s", w.Version, c.Self.Version), Fix: fixRestart,
		}
	}
	return []CheckResult{cfg, ver}
}

func fileText(f string) string {
	if f == "" {
		return "no config file"
	}
	return f
}

func nameText(n string) string {
	if n == "" {
		return "(unset)"
	}
	return n
}
