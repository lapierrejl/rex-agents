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

// WaitTimeout is a wait that gave up at its timeout.
type WaitTimeout struct{ Msg string }

func (e *WaitTimeout) Error() string { return e.Msg }

// Waiter waits on a pane's state, or on the turn a queue entry started.
type Waiter struct {
	Backend  backend.Backend
	Adapters *agent.Registry
	Queue    store.QueueStore
	Clock    clock.Clock
	// Poll is the pause between inspections.
	Poll  time.Duration
	Rules core.Rules
}

// EntryResult is how an entry wait ended. Rec is nil when the pane had no
// record, or when the turn ended before any poll saw its end.
type EntryResult struct {
	Pane string
	// Entry is the entry's state at the last look: waiting, delivering or taken.
	Entry string
	State core.State
	Rec   *backend.StatusRecord
}

// WaitState polls until the pane is in a wanted state.
func (w Waiter) WaitState(ctx context.Context, ref backend.PaneRef, want map[core.State]bool, timeout time.Duration) (PaneState, error) {
	return w.pollPane(ctx, ref, timeout, func(ps PaneState) (bool, error) { return want[ps.State], nil }, func(ps PaneState) error {
		if ps.State == "" {
			return &WaitTimeout{"timed out before the pane answered"}
		}
		return &WaitTimeout{fmt.Sprintf("timed out; the pane is %s", ps.State)}
	})
}

// pollPane inspects the pane every Poll until check says stop. With a
// timeout, both an inspection and the pause between inspections stop at the
// deadline, and timedOut gives the error from the last state seen.
func (w Waiter) pollPane(ctx context.Context, ref backend.PaneRef, timeout time.Duration, check func(PaneState) (bool, error), timedOut func(PaneState) error) (PaneState, error) {
	var deadline time.Time
	if timeout > 0 {
		deadline = w.Clock.Now().Add(timeout)
	}
	var ps PaneState
	for {
		ictx, stop := ctx, func() {}
		if !deadline.IsZero() {
			c, cancel := context.WithCancel(ctx)
			t := w.Clock.AfterFunc(max(deadline.Sub(w.Clock.Now()), 0), cancel)
			ictx, stop = c, func() { t.Stop(); cancel() }
		}
		next, err := Inspect(ictx, w.Backend, w.Adapters, ref)
		overran := ctx.Err() == nil && ictx.Err() != nil
		stop()
		if overran {
			return ps, timedOut(ps)
		}
		ps = next
		if errors.Is(err, backend.ErrNoPane) {
			return ps, fmt.Errorf("pane %s is gone", ref.Pane)
		}
		if err != nil {
			return ps, err
		}
		if ok, err := check(ps); ok || err != nil {
			return ps, err
		}
		pause := w.Poll
		if !deadline.IsZero() {
			left := deadline.Sub(w.Clock.Now())
			if left <= 0 {
				return ps, timedOut(ps)
			}
			pause = min(pause, left)
		}
		if err := clock.Sleep(ctx, w.Clock, pause); err != nil {
			return ps, err
		}
	}
}

// WaitEntry waits until the pane has ended the turn entry id started, or is
// in a wanted never-type state while the entry is still queued.
func (w Waiter) WaitEntry(ctx context.Context, id string, want map[core.State]bool, timeout time.Duration) (EntryResult, error) {
	ref, _, first, err := w.Queue.Find(ctx, id)
	if err != nil {
		return EntryResult{}, err
	}
	var entry string // the entry's state at the last look: waiting, delivering or taken
	// moved is set once this wait has seen the pane in a state not wanted,
	// from a record written at or after the typing: the turn has started. A
	// record's UpdatedAt also moves when it repeats a state, so a wanted state
	// alone could be the turn before, sent again. A wait that starts once the
	// entry is taken cannot see the turn start, so it takes a record from
	// after the typing as this turn's.
	moved := first != nil && first.Outcome == store.Taken
	// endedBefore is set when the turn ended before any poll saw its end.
	endedBefore := false
	sawMove := func(ps PaneState, typedAt time.Time) {
		if !typedAt.IsZero() && !want[ps.State] && ps.Rec != nil && !ps.Rec.UpdatedAt.Before(typedAt) {
			moved = true
		}
	}
	check := func(ps PaneState) (bool, error) {
		_, e, fin, err := w.Queue.Find(ctx, id)
		switch {
		case errors.Is(err, store.ErrNoEntry):
			// Seen at the start, so it left with no record: a watcher older than this one keeps none.
			return false, fmt.Errorf("%s left the queue with no record; the watcher may be an older rex-agents: restart it with rex-agents service restart", id)
		case err != nil:
			return false, err
		case fin == nil && e.State == core.EntryStalled:
			return false, fmt.Errorf("%s stalled: typed at %s but not taken; it stays queued (rex-agents queue rm %s releases the queue)",
				id, e.TypedAt.Format(time.RFC3339), id)
		case fin == nil:
			entry = string(e.State)
			sawMove(ps, e.TypedAt)
			return want[ps.State] && w.Rules.IsNeverType(ps.State), nil
		case fin.Outcome == store.Removed && fin.TypedAt.IsZero():
			return false, fmt.Errorf("%s was removed before it was typed", id)
		case fin.Outcome == store.Removed:
			return false, fmt.Errorf("%s was removed after it was typed, before the pane took it", id)
		}
		entry = string(store.Taken)
		// The watcher types only into a pane at rest, so a later entry typed
		// means this turn has ended, though no poll saw its end.
		if later, err := w.typedAfter(ctx, ref, id, fin.TypedAt); err != nil || later {
			endedBefore = later
			return later, err
		}
		sawMove(ps, fin.TypedAt)
		return moved && want[ps.State] && ps.Rec != nil && !ps.Rec.UpdatedAt.Before(fin.TypedAt), nil
	}
	timedOut := func(ps PaneState) error {
		switch {
		case entry == string(core.EntryWaiting):
			return &WaitTimeout{fmt.Sprintf("timed out; %s is waiting", id)}
		case ps.State == "":
			return &WaitTimeout{"timed out before the pane answered"}
		}
		return &WaitTimeout{fmt.Sprintf("timed out; the pane is %s", ps.State)}
	}
	ps, err := w.pollPane(ctx, ref, timeout, check, timedOut)
	if err != nil {
		return EntryResult{}, err
	}
	if endedBefore {
		// The state is the next turn's: report the end of a turn instead.
		return EntryResult{Pane: ref.Pane, Entry: entry, State: w.Rules.TurnEndAs}, nil
	}
	return EntryResult{Pane: ref.Pane, Entry: entry, State: ps.State, Rec: ps.Rec}, nil
}

// typedAfter reports whether an entry other than id was typed into the pane
// after t.
func (w Waiter) typedAfter(ctx context.Context, ref backend.PaneRef, id string, t time.Time) (bool, error) {
	live, err := w.Queue.List(ctx, ref)
	if err != nil {
		return false, err
	}
	for _, e := range live {
		if e.ID != id && e.TypedAt.After(t) {
			return true, nil
		}
	}
	done, err := w.Queue.Finished(ctx, ref)
	if err != nil {
		return false, err
	}
	for _, f := range done {
		if f.ID != id && f.TypedAt.After(t) {
			return true, nil
		}
	}
	return false, nil
}
