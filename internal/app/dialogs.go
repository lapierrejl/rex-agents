package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// ErrTrustStays: the trust keys were sent and the dialog is still up.
var ErrTrustStays = errors.New("the trust dialog is still showing after its keys were sent")

// Dialogs answers the dialogs the config says to answer, in panes rex-agents
// started. It never answers a permission prompt: that is respond's job, on a
// person's choice.
type Dialogs struct {
	Backend  backend.Backend
	Adapters *agent.Registry
	Clock    clock.Clock
	// Marks holds which panes were started here and which trust dialog was
	// last keyed.
	Marks store.MarkStore
	// Poll is how often the screen is read while waiting for a dialog to
	// clear; Timeout is how long to wait.
	Poll, Timeout time.Duration
	// Lock serialises answerers of one pane (start-agent, the watcher,
	// respond), so two never press keys for the same dialog.
	Lock func(ctx context.Context, name string) (release func(), err error)
}

// WithLock runs fn holding the pane's dialog lock.
func (d *Dialogs) WithLock(ctx context.Context, ref backend.PaneRef, fn func() error) error {
	release, err := d.Lock(ctx, "dialog-"+ref.Pane)
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

// Register marks a pane as started by rex-agents, so the watcher may answer
// its trust dialogs. A pane someone opened by hand is never registered.
func (d *Dialogs) Register(ctx context.Context, ref backend.PaneRef) error {
	now := d.Clock.Now()
	return d.Marks.Update(ctx, ref, func(m core.Marks) (core.Marks, error) {
		m.StartedAt = now
		// Turn stamps belong to the agent that wrote them, not to the pane.
		m.TurnEndedAt, m.TurnStartedAt = time.Time{}, time.Time{}
		return m, nil
	})
}

func (d *Dialogs) started(ctx context.Context, ref backend.PaneRef) (bool, error) {
	m, err := d.Marks.Get(ctx, ref)
	return !m.StartedAt.IsZero(), err
}

func (d *Dialogs) triedID(ctx context.Context, ref backend.PaneRef) (string, error) {
	m, err := d.Marks.Get(ctx, ref)
	return m.TrustTried, err
}

func (d *Dialogs) setTried(ctx context.Context, ref backend.PaneRef, id string) error {
	return d.Marks.Update(ctx, ref, func(m core.Marks) (core.Marks, error) {
		m.TrustTried = id
		return m, nil
	})
}

// AcceptTrust presses the adapter's trust keys if, and only if, the pane
// shows that agent's trust dialog right now, the config accepts it, and
// these keys were not already sent for this same dialog; then it waits for the
// dialog to clear. accepted is false when nothing was sent. The caller has
// established that the pane is one rex-agents started.
func (d *Dialogs) AcceptTrust(ctx context.Context, ad *agent.Adapter, ref backend.PaneRef) (accepted bool, err error) {
	err = d.WithLock(ctx, ref, func() error {
		accepted, err = d.acceptLocked(ctx, ad, ref)
		return err
	})
	return accepted, err
}

func (d *Dialogs) acceptLocked(ctx context.Context, ad *agent.Adapter, ref backend.PaneRef) (bool, error) {
	rec, s, err := readPane(ctx, d.Backend, ref)
	if err != nil {
		return false, err
	}
	dlg, ok := ad.Trust(rec, s)
	if !ok {
		return false, nil
	}
	if tried, err := d.triedID(ctx, ref); err != nil || tried == dlg.ID {
		return false, err
	}
	// One more read right before the first key: the dialog must still be the
	// one decided on. Keys after the first are not rechecked.
	rec, s, err = readPane(ctx, d.Backend, ref)
	if err != nil {
		return false, err
	}
	if again, ok := ad.Trust(rec, s); !ok || again.ID != dlg.ID {
		return false, nil
	}
	if err := d.setTried(ctx, ref, dlg.ID); err != nil {
		return false, err
	}
	for _, k := range dlg.Keys {
		if err := d.Backend.SendKey(ctx, ref, k); err != nil {
			return true, err
		}
	}
	deadline := d.Clock.Now().Add(d.Timeout)
	for {
		if err := clock.Sleep(ctx, d.Clock, d.Poll); err != nil {
			return true, err
		}
		if rec, s, err = readPane(ctx, d.Backend, ref); err != nil {
			return true, fmt.Errorf("after the trust keys: %w", err)
		}
		if ad.Readiness(rec, s) != agent.TrustPrompt {
			return true, d.setTried(ctx, ref, "")
		}
		if !d.Clock.Now().Before(deadline) {
			return true, ErrTrustStays
		}
	}
}

// OnPane is the watcher's look at one pane: if rex-agents started it and its
// adapter reads a trust dialog the config accepts, accept it. A pane someone
// opened by hand, or with no adapter, is left alone.
func (d *Dialogs) OnPane(ctx context.Context, ref backend.PaneRef) (accepted bool, err error) {
	rec, err := d.Backend.Status(ctx, ref)
	if err != nil || rec == nil {
		return false, err
	}
	ad, ok := d.Adapters.ForApp(rec.App)
	if !ok {
		return false, nil
	}
	// A pane whose record is not in a never-type state cannot be on a trust
	// dialog (screen rules count only then), so most events end here without
	// reading the screen.
	if ad.Readiness(rec, backend.Screen{}) == agent.Ready {
		return false, nil
	}
	if started, err := d.started(ctx, ref); err != nil || !started {
		return false, err
	}
	return d.AcceptTrust(ctx, ad, ref)
}
