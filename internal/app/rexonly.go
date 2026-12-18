package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// resolveOn is the pane q names on be, and the ids of the server it read: a
// full id as it stands, and a label or suffix matched over one read of the
// panes that report a status. A read that failed is an UnreachableError,
// unless the server said it has no such pane.
func resolveOn(ctx context.Context, be backend.Backend, q string) (backend.PaneRef, backend.ServerID, error) {
	id := ""
	if backend.IsFullID(q) {
		id = q
	}
	snap, err := be.Snapshot(ctx, id)
	switch {
	case errors.Is(err, backend.ErrNoPane):
		return backend.PaneRef{}, backend.ServerID{}, err
	case err != nil:
		return backend.PaneRef{}, backend.ServerID{}, &remote.UnreachableError{Err: err}
	}
	panes := make([]backend.PaneInfo, len(snap.Panes))
	for i, s := range snap.Panes {
		panes[i] = s.PaneInfo
	}
	ref, err := backend.Match(panes, q)
	return ref, snap.Server, err
}

// PaneRoute is how a command reaches the pane -w names.
type PaneRoute int

const (
	// PaneHere is a pane on this machine, for the caller to resolve.
	PaneHere PaneRoute = iota
	// PaneForward is a pane on another machine, where the command runs.
	PaneForward
	// PaneServer is a pane on another machine, found and read through that
	// machine's Rex alone.
	PaneServer
)

// Located is where a -w points. Target is how it was read. Backend, Reader
// and Ref are set for PaneServer, where Reader reads the pane in one Snapshot
// call, and for a PaneHere that was resolved.
type Located struct {
	Route   PaneRoute
	Target  core.Target
	To      remote.Dest
	Query   string
	Backend backend.Backend
	Ref     backend.PaneRef
	Reader  PaneReader
}

// Machine is the machine the pane is on, as the person is told it.
func (l Located) Machine() string {
	if l.Route == PaneHere {
		return "this machine"
	}
	return l.To.Name
}

// Locator decides how a command reaches the pane -w names.
type Locator struct {
	Servers     backend.Servers
	Destination Destination
	Local       backend.Backend
	Adapters    *agent.Registry
}

// HereError is a -w that names a pane here where a pane on another machine
// is needed. Target is how the -w was read.
type HereError struct{ Target core.Target }

func (e *HereError) Error() string { return "the pane is on this machine" }

// Locate is where the pane window names is, for a command that runs where
// its pane is: PaneHere, unresolved, or PaneForward. Its errors are worded
// for the person.
func (l Locator) Locate(ctx context.Context, window string) (Located, error) {
	t, to, err := l.target(ctx, window)
	switch {
	case err != nil:
		return Located{}, err
	case t.Host == "":
		return Located{Route: PaneHere, Target: t, Query: t.Query}, nil
	}
	return Located{Route: PaneForward, Target: t, To: to, Query: t.Query}, nil
}

// Resolve is Locate with a pane here resolved here.
func (l Locator) Resolve(ctx context.Context, window string) (Located, error) {
	got, err := l.Locate(ctx, window)
	if err != nil || got.Route != PaneHere {
		return got, err
	}
	return l.Find(ctx, got)
}

// ThroughRex is the pane window names read through Rex alone: one on another
// machine through that machine's Rex (PaneServer), one here resolved here.
func (l Locator) ThroughRex(ctx context.Context, window string) (Located, error) {
	t, to, err := l.target(ctx, window)
	switch {
	case err != nil:
		return Located{}, err
	case t.Host == "":
		return l.Find(ctx, Located{Route: PaneHere, Target: t, Query: t.Query})
	}
	return l.through(ctx, t, to)
}

// RexOnly is ThroughRex for a pane that must be on another machine: one here
// is a *HereError.
func (l Locator) RexOnly(ctx context.Context, window string) (Located, error) {
	t, to, err := l.target(ctx, window)
	switch {
	case err != nil:
		return Located{}, err
	case t.Host == "":
		return Located{}, &HereError{Target: t}
	}
	return l.through(ctx, t, to)
}

// target is the pane window names, and the machine it is on when that is
// another one, which then needs a pane named.
func (l Locator) target(ctx context.Context, window string) (core.Target, remote.Dest, error) {
	t, m, err := l.Destination.Directory.Target(ctx, window)
	switch {
	case err != nil:
		return core.Target{}, remote.Dest{}, err
	case t.Host == "":
		return t, remote.Dest{}, nil
	case t.Query == "":
		return core.Target{}, remote.Dest{}, fmt.Errorf("-w %s names no pane: give PANE@%s", window, t.Host)
	}
	to, err := m.Dest()
	return t, to, err
}

// Find resolves a pane here, which Locate leaves unresolved, and sets its
// Backend, Reader and Ref.
func (l Locator) Find(ctx context.Context, got Located) (Located, error) {
	ref, err := l.Local.Resolve(ctx, got.Query)
	if err != nil {
		if errors.Is(err, backend.ErrNoPane) {
			err = fmt.Errorf("%w%s", err, l.Destination.Hint(got.Target))
		}
		return Located{}, err
	}
	got.Backend, got.Reader, got.Ref = l.Local, DirectReader{l.Local, l.Adapters}, ref
	return got, nil
}

// through is a pane on another machine, read through that machine's Rex, by
// the routes and the rules every call to a machine follows.
func (l Locator) through(ctx context.Context, t core.Target, to remote.Dest) (Located, error) {
	var got Located
	err := remote.Reach{Directory: l.Destination.Directory}.Try(ctx, to, func(h remote.Dest) error {
		be := l.Servers.Server(h.Server)
		ref, server, err := resolveOn(ctx, be, t.Query)
		switch {
		case err != nil:
			return fmt.Errorf("%s: %w", h.Name, err)
		case !remote.AnswersAs(h, server):
			return remote.ErrOtherMachine
		}
		got = Located{Route: PaneServer, Target: t, To: h, Query: t.Query, Backend: be, Reader: SnapshotReader{be, l.Adapters}, Ref: ref}
		return nil
	})
	return got, err
}
