package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Interrupter stops a working agent's turn, on a person's choice. Working and
// at rest are the pane's state corrected by its turn hooks, as the watcher
// reads it.
type Interrupter struct {
	Backend backend.Backend
	Rules   core.Rules
	// Dialogs holds the pane's lock from the first read until the agent rests
	// or the wait ends, so a second interrupt finds it no longer working.
	Dialogs *Dialogs
	Reader  PaneReader
	Marks   store.MarkStore
	// Waiter polls the pane until it rests or Timeout passes.
	Waiter  Waiter
	Timeout time.Duration
	Enqueue Enqueue
}

// Box is what interrupt found in the agent's input box once it rested.
type Box string

const (
	BoxEmpty Box = "empty"
	// BoxCleared: the box held text, and the clear-input keys were pressed.
	BoxCleared Box = "cleared"
	// BoxKept: the box held text and the agent has no clear-input keys, so
	// the prompt waits until the box is empty.
	BoxKept Box = "kept"
	// BoxNotCleared: clearing the box failed after the prompt was queued.
	BoxNotCleared Box = "not_cleared"
)

// Queued is a stop followed by a queued prompt: the state the agent rested
// in, the entry, what was in the input box, and the pane's other entries,
// all behind it.
type Queued struct {
	State   core.State
	Entry   core.Entry
	Box     Box
	Harness string
	Behind  []core.Entry
}

// Stop presses the agent's interrupt key, only if the pane has an adapter
// with one and is working both when first read and just before the key, then
// waits for it to rest. A *Refusal means nothing was pressed; a *WaitTimeout
// means the key was pressed and the agent did not rest in time.
func (in Interrupter) Stop(ctx context.Context, ref backend.PaneRef) (core.State, error) {
	var rested core.State
	err := in.Dialogs.WithLock(ctx, ref, func() (err error) {
		rested, err = in.stop(ctx, ref)
		return err
	})
	return rested, err
}

// NotQueued is an agent stopped whose prompt the queue then refused, as when
// an entry filled it between the check and the add.
type NotQueued struct{ Err error }

func (e *NotQueued) Error() string {
	return "the agent was stopped, but the prompt was not queued: " + e.Err.Error()
}

func (e *NotQueued) Unwrap() error { return e.Err }

// NotCleared is a prompt queued as Entry whose clear of the input box failed.
type NotCleared struct {
	Entry core.Entry
	Err   error
}

func (e *NotCleared) Error() string {
	return fmt.Sprintf("the prompt was queued as %s, but the input box was not cleared: %v", e.Entry.ID, e.Err)
}

func (e *NotCleared) Unwrap() error { return e.Err }

// StopThenQueue is Stop, then prompt put at the head of the pane's queue from
// from, and then the text the stopped agent left in its input box cleared. The
// entry is added before the clear: the watcher types nothing while the box
// holds text, so no older entry is typed first. A prompt the queue would
// refuse, for its size, its emptiness or a full queue, is refused before
// anything is pressed.
func (in Interrupter) StopThenQueue(ctx context.Context, ref backend.PaneRef, from Caller, prompt string) (Queued, error) {
	var q Queued
	err := in.Dialogs.WithLock(ctx, ref, func() (err error) {
		entries, err := in.Enqueue.Queuer.Queue.List(ctx, ref)
		if err != nil {
			return err
		}
		if err := core.ValidateAdd(entries, prompt, in.Rules); err != nil {
			return err
		}
		if q.State, err = in.stop(ctx, ref); err != nil {
			return err
		}
		if q.Entry, err = in.Enqueue.AddFirst(ctx, ref, from, prompt); err != nil {
			return &NotQueued{err}
		}
		if q.Box, q.Harness, err = in.clearBox(ctx, ref); err != nil {
			q.Box = BoxNotCleared
			return &NotCleared{q.Entry, err}
		}
		return nil
	})
	if err != nil {
		return q, err
	}
	q.Behind, err = in.behind(ctx, ref, q.Entry.ID)
	return q, err
}

func (in Interrupter) stop(ctx context.Context, ref backend.PaneRef) (core.State, error) {
	if err := in.press(ctx, ref); err != nil {
		return "", err
	}
	return in.waitRest(ctx, ref)
}

// clearBox presses the agent's clear-input keys if its input box holds text.
// A box the adapter cannot find counts as empty, as it does for the draft
// guard.
func (in Interrupter) clearBox(ctx context.Context, ref backend.PaneRef) (Box, string, error) {
	ps, err := in.Reader.Inspect(ctx, ref)
	if err != nil {
		return "", "", err
	}
	if !ps.Adapted {
		return "", "", errors.New("the pane no longer runs an agent")
	}
	name := ps.Adapter.Name()
	if typed, _, ok := ps.Adapter.InputBox(ps.Screen); !ok || typed == "" {
		return BoxEmpty, name, nil
	}
	keys, ok := ps.Adapter.ClearInputKeys()
	if !ok {
		return BoxKept, name, nil
	}
	return BoxCleared, name, in.Backend.SendKey(ctx, ref, keys...)
}

func (in Interrupter) press(ctx context.Context, ref backend.PaneRef) error {
	ps, st, err := in.read(ctx, ref)
	if err != nil {
		return err
	}
	if !ps.Adapted {
		return &Refusal{Kind: NoAdapter}
	}
	if !in.Rules.IsWorking(st) {
		return &Refusal{Kind: NotWorking, State: st}
	}
	key, ok := ps.Adapter.InterruptKey()
	if !ok {
		return &Refusal{Kind: NoInterruptKey, Harness: ps.Adapter.Name()}
	}
	if _, st, err = in.read(ctx, ref); err != nil {
		return err
	}
	if !in.Rules.IsWorking(st) {
		return &Refusal{Kind: StoppedWorking, State: st}
	}
	return in.Backend.SendKey(ctx, ref, key)
}

// read is the pane and its state corrected by the turn hooks.
func (in Interrupter) read(ctx context.Context, ref backend.PaneRef) (PaneState, core.State, error) {
	ps, err := in.Reader.Inspect(ctx, ref)
	if err != nil {
		return ps, "", err
	}
	st, err := in.hooked(ctx, ps)
	return ps, st, err
}

func (in Interrupter) hooked(ctx context.Context, ps PaneState) (core.State, error) {
	m, err := in.Marks.Get(ctx, ps.Ref)
	if err != nil {
		return "", err
	}
	return in.Rules.WithTurnHooks(core.Snapshot{State: ps.State, OwnerMatches: true}, m).State, nil
}

func (in Interrupter) waitRest(ctx context.Context, ref backend.PaneRef) (core.State, error) {
	var st core.State
	rests := func(ps PaneState) (bool, error) {
		var err error
		st, err = in.hooked(ctx, ps)
		return in.Rules.Typable(st), err
	}
	_, err := in.Waiter.pollPane(ctx, ref, in.Timeout, rests, func(PaneState) error {
		return &WaitTimeout{fmt.Sprintf("the interrupt key was pressed, but the agent did not come to rest within %s (it is %s)", in.Timeout, st)}
	})
	return st, err
}

// behind is the pane's entries other than id, in queue order.
func (in Interrupter) behind(ctx context.Context, ref backend.PaneRef, id string) ([]core.Entry, error) {
	entries, err := in.Enqueue.Queuer.Queue.List(ctx, ref)
	return slices.DeleteFunc(entries, func(e core.Entry) bool { return e.ID == id }), err
}
