package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
)

// PaneReader reads a pane for a command that answers its prompt: its state,
// and again just before a key is pressed.
type PaneReader interface {
	// Inspect is the pane's record, screen and state.
	Inspect(ctx context.Context, ref backend.PaneRef) (PaneState, error)
	// Reread is the screen, and then the record: a prompt that replaces the
	// one chosen in between shows as a new record.
	Reread(ctx context.Context, ref backend.PaneRef) (*backend.StatusRecord, backend.Screen, error)
}

// DirectReader reads a pane one call at a time.
type DirectReader struct {
	Backend  backend.Backend
	Adapters *agent.Registry
}

func (r DirectReader) Inspect(ctx context.Context, ref backend.PaneRef) (PaneState, error) {
	return Inspect(ctx, r.Backend, r.Adapters, ref)
}

func (r DirectReader) Reread(ctx context.Context, ref backend.PaneRef) (*backend.StatusRecord, backend.Screen, error) {
	screen, err := r.Backend.Capture(ctx, ref)
	if err != nil {
		return nil, backend.Screen{}, err
	}
	rec, err := r.Backend.Status(ctx, ref)
	return rec, screen, err
}

// SnapshotReader reads a pane in one Backend.Snapshot call each time, as a
// pane on another machine's server is read.
type SnapshotReader struct {
	Backend  backend.Backend
	Adapters *agent.Registry
}

func (r SnapshotReader) Inspect(ctx context.Context, ref backend.PaneRef) (PaneState, error) {
	return InspectSnapshot(ctx, r.Backend, r.Adapters, ref)
}

func (r SnapshotReader) Reread(ctx context.Context, ref backend.PaneRef) (*backend.StatusRecord, backend.Screen, error) {
	ps, err := r.Inspect(ctx, ref)
	return ps.Rec, ps.Screen, err
}
