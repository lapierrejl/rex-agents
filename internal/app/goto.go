package app

import (
	"context"
	"fmt"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// NotShownError is a pane the person's app was not switched to, with where
// to find it by hand.
type NotShownError struct {
	Machine, Session, Tab string
	Err                   error
}

func (e *NotShownError) Error() string {
	return fmt.Sprintf("could not go to the agent: %v. It is on %s, in session %q, tab %q.", e.Err, e.Machine, e.Session, e.Tab)
}

func (e *NotShownError) Unwrap() error { return e.Err }

// Selection is a tab for a Rex menu to select itself, with a queued action.
type Selection struct {
	Session string `json:"session_id"`
	Tab     string `json:"window_id"`
}

// GoTo takes a person to the pane -w names, here or through another
// machine's Rex alone.
type GoTo struct {
	Locator Locator
	Timeout time.Duration
}

// Focus makes the pane window names the focused one of its session.
func (g GoTo) Focus(ctx context.Context, window string) (backend.PaneRef, error) {
	loc, err := g.Locator.ThroughRex(ctx, window)
	if err != nil {
		return backend.PaneRef{}, err
	}
	return loc.Ref, loc.Backend.Focus(ctx, loc.Ref)
}

// Show focuses the pane window names and asks the app to show its tab.
func (g GoTo) Show(ctx context.Context, window string) (backend.PaneRef, error) {
	loc, err := g.Locator.ThroughRex(ctx, window)
	if err != nil {
		return backend.PaneRef{}, err
	}
	return loc.Ref, g.show(ctx, loc)
}

// SelectOrShow is Show for a Rex action, given the instance id of the server
// in front: when that is the pane's server, the tab is returned for the
// action to select, which needs no permission from the app, and the app is
// not asked.
func (g GoTo) SelectOrShow(ctx context.Context, window, front string) (*Selection, error) {
	loc, err := g.Locator.ThroughRex(ctx, window)
	if err != nil {
		return nil, err
	}
	return g.selectOrShow(ctx, loc, front)
}

// show is Show for the pane loc found, through loc's Backend, the server that
// owns the pane.
func (g GoTo) show(ctx context.Context, loc Located) error {
	_, err := g.pane(ctx, loc, func(backend.ServerID) bool { return false })
	return err
}

func (g GoTo) selectOrShow(ctx context.Context, loc Located, front string) (*Selection, error) {
	return g.pane(ctx, loc, func(seen backend.ServerID) bool { return remote.InFront(front, seen) })
}

func (g GoTo) pane(ctx context.Context, loc Located, inFront func(backend.ServerID) bool) (*Selection, error) {
	be, machine := loc.Backend, loc.Machine()
	timeout := g.Timeout
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	snap, err := be.Snapshot(ctx, loc.Ref.Pane)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = noAnswer(timeout)
		}
		return nil, fmt.Errorf("could not go to the agent on %s: %w", machine, err)
	}
	s := snap.Panes[0]
	err = be.Focus(ctx, s.Ref)
	if err == nil && inFront(snap.Server) {
		return &Selection{Session: s.Ref.Session, Tab: s.TabID}, nil
	}
	if err == nil {
		// Half, so an app that never answers is reported in Rex's words.
		err = be.Show(ctx, s.Ref, s.TabID, timeout/2)
	}
	if err == nil {
		return nil, nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		err = noAnswer(timeout)
	}
	session := s.SessionLabel
	if session == "" {
		session = s.Ref.Session
	}
	return nil, &NotShownError{Machine: machine, Session: session, Tab: s.TabLabel, Err: err}
}
