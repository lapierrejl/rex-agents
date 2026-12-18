// Package wire builds the stores, the deliverer and the watcher from config,
// so main only picks the process's environment.
package wire

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/deliver"
	"github.com/lapierrejl/rex-agents/internal/lock"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/file"
	"github.com/lapierrejl/rex-agents/internal/version"
	"github.com/lapierrejl/rex-agents/internal/watcher"
)

type Graph struct {
	Outbox    *outbox.Outbox
	Dialogs   *app.Dialogs
	Store     *file.Store
	Deliverer *deliver.Deliverer
	Watcher   *watcher.Watcher
}

// OpenStore opens the file stores under dir. logf receives what they cannot
// return to a caller.
func OpenStore(cfg config.Config, dir string, clk clock.Clock, logf func(string, ...any)) (*file.Store, error) {
	return file.Open(file.OptionsFrom(cfg, dir, clk, func(err error) { logf("store: %v", err) }))
}

// Machines builds the directory of the machines this one reaches and the Peer
// that runs a command on one by its routes, giving it this machine's host id,
// around next. hosts is what rex
// knows of other machines. logf is told once if what the directory kept
// cannot be read or written.
func Machines(cfg config.Config, st *file.Store, hosts remote.Hosts, next remote.Peer, logf func(string, ...any)) (remote.Directory, remote.Peer) {
	var once sync.Once
	warn := func(err error) {
		once.Do(func() {
			logf("what was learned about other machines could not be read or written: %v; going on without it", err)
		})
	}
	dir := remote.Directory{Config: cfg, Hosts: hosts, Routes: st.Routes(), Warn: warn}
	return dir, remote.Router{Next: remote.SenderID{Next: next, Hosts: hosts}, Directory: dir}
}

// Build connects the stores, opened under dir, to the deliverer and the
// watcher. machines is the directory Machines built. logf receives what the
// watcher cannot return to a caller.
func Build(cfg config.Config, dir string, st *file.Store, be backend.Backend, peer remote.Peer, machines remote.Directory, reg *agent.Registry, clk clock.Clock, logf func(string, ...any)) *Graph {
	audit := func(ctx context.Context, t file.Typing) {
		if err := st.Audit(ctx, t); err != nil {
			logf("audit: %v", err)
		}
	}
	ob := outbox.FromConfig(cfg)
	ob.Store, ob.Peer, ob.Machines, ob.Clock, ob.Mail, ob.Backend = st.Outbox(), peer, machines, clk, st.Mail(), be
	ob.Audit = func(ctx context.Context, e outbox.Event) {
		id, _ := e.Mail.For.ID()
		audit(ctx, file.Typing{
			At: clk.Now(), Pane: backend.PaneRef{Host: e.Mail.Host, Pane: e.Mail.Target}, Action: e.Action, EntryID: e.Mail.ID, Detail: e.Detail, HostID: id,
		})
	}
	locks := lock.Files{Dir: filepath.Join(dir, "locks"), Poll: cfg.Timing.LockRetry.Std()}
	d := &deliver.Deliverer{
		Backend: be, Outbox: &ob, Self: cfg.Host.Name,
		Mail: st.Mail(), Queue: st.Queue(), Marks: st.Marks(), Clock: clk, Rules: cfg.Rules(),
		Machines: machines, Hints: Hints(reg, be), Submit: Submit(reg, be), Logf: logf,
		Audit: func(ctx context.Context, t deliver.Typed) {
			audit(ctx, file.Typing{
				At: clk.Now(), Pane: t.Pane, Action: deliver.TypingAction(t.Kind), EntryID: t.EntryID,
				StateBefore: t.State, Verdict: t.Verdict(),
			})
		},
		AuditGate: func(ctx context.Context, g deliver.Gated) {
			audit(ctx, file.Typing{At: clk.Now(), Pane: g.Pane, Action: g.Verdict, EntryID: g.EntryID, StateBefore: g.State})
		},
	}
	dlg := &app.Dialogs{
		Backend: be, Adapters: reg, Clock: clk, Marks: st.Marks(),
		Poll: cfg.Timing.Poll.Std(), Timeout: cfg.Timing.StartTimeout.Std(),
		Lock: locks.Lock,
	}
	w := watcher.New(watcher.Options{
		Backend: be, Deliver: d, Queue: st.Queue(), Mail: st.Mail(), Changes: st, Known: st.Panes, Prune: st.Prune, Clock: clk, Dialogs: dlg.OnPane,
		Exclusive: func() (func(), error) {
			release, err := locks.TryLock("watcher")
			if errors.Is(err, lock.ErrHeld) {
				return nil, fmt.Errorf("another rex-agents watch is already running on %s", dir)
			}
			return release, err
		},
		// Recorded once the lock is held, so one watcher at a time writes it.
		Started: func(ctx context.Context) error {
			return st.WatcherInfo().Put(ctx, store.WatcherInfo{
				Version: version.String(), PID: os.Getpid(), ConfigFile: cfg.File, HostName: cfg.Host.Name,
			})
		},
		Outbox: &ob, OutboxRetry: cfg.Timing.OutboxRetry.Std(), OutboxRetryMax: cfg.Timing.OutboxRetryMax.Std(),
		Poll: cfg.Timing.Poll.Std(), PruneEvery: cfg.Timing.Prune.Std(),
		ReconnectMin: cfg.Rex.ReconnectMin.Std(), ReconnectMax: cfg.Rex.ReconnectMax.Std(),
		ErrorRetry: cfg.Timing.ErrorRetry.Std(), ShutdownGrace: cfg.Timing.ShutdownGrace.Std(),
		Log: logf,
	})
	return &Graph{Outbox: &ob, Dialogs: dlg, Store: st, Deliverer: d, Watcher: w}
}
