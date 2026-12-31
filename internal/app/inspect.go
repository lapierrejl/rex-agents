package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
)

// PaneState is what is known about one pane right now.
type PaneState struct {
	Ref     backend.PaneRef
	Rec     *backend.StatusRecord
	Adapter *agent.Adapter
	Adapted bool
	Screen  backend.Screen
	// State is the effective state: a record whose owner is gone, or no
	// record, reads unknown.
	State core.State
}

// AdapterFor finds the adapter for the program reporting in a pane, and the
// record it reports.
func AdapterFor(ctx context.Context, be backend.Backend, adapters *agent.Registry, ref backend.PaneRef) (*agent.Adapter, bool, *backend.StatusRecord, error) {
	rec, err := be.Status(ctx, ref)
	if err != nil {
		return nil, false, nil, err
	}
	a, adapted := adapterFor(adapters, rec)
	return a, adapted, rec, nil
}

func adapterFor(adapters *agent.Registry, rec *backend.StatusRecord) (*agent.Adapter, bool) {
	app := ""
	if rec != nil {
		app = rec.App
	}
	return adapters.ForApp(app)
}

// readPane reads a pane's record, and then its screen.
func readPane(ctx context.Context, be backend.Backend, ref backend.PaneRef) (*backend.StatusRecord, backend.Screen, error) {
	rec, err := be.Status(ctx, ref)
	if err != nil {
		return nil, backend.Screen{}, err
	}
	s, err := be.Capture(ctx, ref)
	return rec, s, err
}

// stateOf is the state of a pane showing screen and reporting rec, whose
// foreground process is fgPID.
func stateOf(ad *agent.Adapter, rec *backend.StatusRecord, screen backend.Screen, fgPID int) core.State {
	if rec != nil && !rec.OwnedBy(fgPID) {
		return core.Unknown
	}
	return ad.State(rec, screen)
}

func fromSnapshot(adapters *agent.Registry, s backend.PaneSnapshot) PaneState {
	ad, adapted := adapterFor(adapters, s.Status)
	ps := PaneState{Ref: s.Ref, Rec: s.Status, Adapter: ad, Adapted: adapted}
	if adapted {
		ps.Screen = s.Screen
	}
	ps.State = stateOf(ad, ps.Rec, ps.Screen, s.FgPID)
	return ps
}

// InspectSnapshot is Inspect with the pane read in one call.
func InspectSnapshot(ctx context.Context, be backend.Backend, adapters *agent.Registry, ref backend.PaneRef) (PaneState, error) {
	snap, err := be.Snapshot(ctx, ref.Pane)
	if err != nil {
		return PaneState{}, err
	}
	return fromSnapshot(adapters, snap.Panes[0]), nil
}

// Inspect reads a pane's record, its screen when an adapter reads it, and
// whether the record's owner still runs there.
func Inspect(ctx context.Context, be backend.Backend, adapters *agent.Registry, ref backend.PaneRef) (PaneState, error) {
	ad, adapted, rec, err := AdapterFor(ctx, be, adapters, ref)
	if err != nil {
		return PaneState{}, err
	}
	ps := PaneState{Ref: ref, Rec: rec, Adapter: ad, Adapted: adapted}
	if adapted {
		if ps.Screen, err = be.Capture(ctx, ref); err != nil {
			return PaneState{}, err
		}
	}
	pid := 0
	if rec != nil && rec.OwnerPID != 0 {
		if pid, _, err = be.Foreground(ctx, ref); err != nil {
			return PaneState{}, err
		}
	}
	ps.State = stateOf(ad, rec, ps.Screen, pid)
	return ps, nil
}

// Input is what is typed in a pane's input box, apart from its dim
// suggestion.
type Input struct{ Typed, Suggestion string }

// PeekInput reads the input box of a pane an adapter reads.
func PeekInput(ctx context.Context, be backend.Backend, adapters *agent.Registry, ref backend.PaneRef) (Input, error) {
	ps, err := Inspect(ctx, be, adapters, ref)
	switch {
	case err != nil:
		return Input{}, err
	case !ps.Adapted:
		return Input{}, errors.New("no adapter for the program in this pane")
	}
	typed, suggestion, ok := ps.Adapter.InputBox(ps.Screen)
	if !ok {
		return Input{}, fmt.Errorf("no input box found for %s", ps.Adapter.Name())
	}
	return Input{typed, suggestion}, nil
}

// DraftHint is what delivery needs to know of the input box of a pane
// reporting rec: generic when no adapter reads the pane, so there is no draft
// guard, and draft when the input box holds typed text, or the adapter has an
// input-box rule and the screen shows no box.
func DraftHint(ctx context.Context, be backend.Backend, adapters *agent.Registry, ref backend.PaneRef, rec *backend.StatusRecord) (generic, draft bool, err error) {
	a, adapted := adapterFor(adapters, rec)
	if !adapted {
		return true, false, nil
	}
	s, err := be.Capture(ctx, ref)
	if err != nil {
		return false, false, err
	}
	typed, _, ok := a.InputBox(s)
	return false, a.HasInputBox() && (!ok || typed != ""), nil
}

// ScreenBlocked reports whether the pane shows a screen a submit must not go
// to: a login or a trust prompt.
func ScreenBlocked(ctx context.Context, be backend.Backend, adapters *agent.Registry, ref backend.PaneRef) (bool, error) {
	rec, s, err := readPane(ctx, be, ref)
	if err != nil {
		return false, err
	}
	a, _ := adapterFor(adapters, rec)
	rd := a.Readiness(rec, s)
	return rd == agent.NotLoggedIn || rd == agent.TrustPrompt, nil
}
