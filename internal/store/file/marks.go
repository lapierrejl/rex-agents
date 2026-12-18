//go:build unix

package file

import (
	"context"
	"path/filepath"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

type marksDoc struct {
	Version     int       `json:"version"`
	LastTypedAt time.Time `json:"last_typed_at,omitzero"`
	LastWakeAt  time.Time `json:"last_wake_at,omitzero"`
	ReleasedAt  time.Time `json:"released_at,omitzero"`
	NoticeMark  uint64    `json:"notice_mark"`
	StartedAt   time.Time `json:"started_at,omitzero"`
	TrustTried  string    `json:"trust_tried,omitempty"`

	TurnEndedAt   time.Time `json:"turn_ended_at,omitzero"`
	TurnStartedAt time.Time `json:"turn_started_at,omitzero"`
}

func (d marksDoc) marks() core.Marks {
	return core.Marks{LastTypedAt: d.LastTypedAt, LastWakeAt: d.LastWakeAt, ReleasedAt: d.ReleasedAt, NoticeMark: d.NoticeMark, StartedAt: d.StartedAt, TrustTried: d.TrustTried,
		TurnEndedAt: d.TurnEndedAt, TurnStartedAt: d.TurnStartedAt}
}

func docOf(m core.Marks) marksDoc {
	return marksDoc{
		Version:     Version,
		LastTypedAt: m.LastTypedAt, LastWakeAt: m.LastWakeAt, ReleasedAt: m.ReleasedAt, NoticeMark: m.NoticeMark,
		StartedAt: m.StartedAt, TrustTried: m.TrustTried,
		TurnEndedAt: m.TurnEndedAt, TurnStartedAt: m.TurnStartedAt,
	}
}

type Marks struct{ s *Store }

func (s *Store) Marks() *Marks { return &Marks{s} }

func (m *Marks) Get(_ context.Context, p backend.PaneRef) (core.Marks, error) {
	dir, err := m.s.paneDir(p)
	if err != nil {
		return core.Marks{}, err
	}
	var d marksDoc
	if _, err := load(filepath.Join(dir, marksFile), &d); err != nil {
		return core.Marks{}, err
	}
	return d.marks(), nil
}

func (m *Marks) Update(ctx context.Context, p backend.PaneRef, fn func(core.Marks) (core.Marks, error)) error {
	return m.s.withPane(ctx, p, func(dir string) error {
		path := filepath.Join(dir, marksFile)
		var d marksDoc
		if _, err := load(path, &d); err != nil {
			return err
		}
		next, err := fn(d.marks())
		if err != nil {
			return err
		}
		return save(path, docOf(next))
	})
}

func (m *Marks) Drop(ctx context.Context, p backend.PaneRef) error {
	return dropFile(ctx, m.s, p, marksFile)
}

var _ store.MarkStore = (*Marks)(nil)
