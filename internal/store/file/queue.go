//go:build unix

package file

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

const seqFile = "queue-seq.json"

type entryJSON struct {
	ID       string          `json:"id"`
	Text     string          `json:"text"`
	By       string          `json:"by"`
	ByHostID string          `json:"by_host_id,omitempty"`
	QueuedAt time.Time       `json:"queued_at"`
	State    core.EntryState `json:"state"`
	TypedAt  time.Time       `json:"typed_at,omitzero"`
}

type finishedJSON struct {
	ID       string        `json:"id"`
	Outcome  store.Outcome `json:"outcome"`
	QueuedAt time.Time     `json:"queued_at"`
	TypedAt  time.Time     `json:"typed_at,omitzero"`
	At       time.Time     `json:"at"`
}

func (f finishedJSON) finished() store.Finished {
	return store.Finished{ID: f.ID, Outcome: f.Outcome, QueuedAt: f.QueuedAt, TypedAt: f.TypedAt, At: f.At}
}

// queueDoc's finished list has no version of its own: an older build drops
// it on its next write.
type queueDoc struct {
	Version  int            `json:"version"`
	Entries  []entryJSON    `json:"entries"`
	Finished []finishedJSON `json:"finished,omitempty"`
}

func (e entryJSON) entry() core.Entry {
	return core.Entry{ID: e.ID, Text: e.Text, By: e.By, ByHostID: e.ByHostID, QueuedAt: e.QueuedAt, State: e.State, TypedAt: e.TypedAt}
}

func fromEntry(e core.Entry) entryJSON {
	return entryJSON{ID: e.ID, Text: e.Text, By: e.By, ByHostID: e.ByHostID, QueuedAt: e.QueuedAt, State: e.State, TypedAt: e.TypedAt}
}

func entries(es []entryJSON) []core.Entry {
	out := make([]core.Entry, len(es))
	for i, e := range es {
		out[i] = e.entry()
	}
	return out
}

type Queue struct{ s *Store }

func (s *Store) Queue() *Queue { return &Queue{s} }

// nextID hands out ids unique across panes, so Remove and Update need only the id.
func (s *Store) nextID(ctx context.Context) (string, error) {
	var id string
	err := s.rootLocked(ctx, func() error {
		path := filepath.Join(s.o.Dir, seqFile)
		var d struct {
			Version int    `json:"version"`
			Last    uint64 `json:"last"`
		}
		if _, err := load(path, &d); err != nil {
			return err
		}
		d.Version = Version
		d.Last++
		id = fmt.Sprintf("q%d", d.Last)
		return save(path, d)
	})
	return id, err
}

func (q *Queue) update(ctx context.Context, p backend.PaneRef, fn func(*queueDoc) error) error {
	return q.s.withPane(ctx, p, func(dir string) error {
		path := filepath.Join(dir, queueFile)
		var d queueDoc
		if _, err := load(path, &d); err != nil {
			return err
		}
		if err := fn(&d); err != nil {
			return err
		}
		d.Version = Version
		return save(path, d)
	})
}

func (q *Queue) Add(ctx context.Context, p backend.PaneRef, e core.Entry) (core.Entry, error) {
	return q.add(ctx, p, e, func(es []entryJSON, e entryJSON) []entryJSON { return append(es, e) })
}

func (q *Queue) AddFirst(ctx context.Context, p backend.PaneRef, e core.Entry) (core.Entry, error) {
	return q.add(ctx, p, e, func(es []entryJSON, e entryJSON) []entryJSON { return slices.Insert(es, 0, e) })
}

// add stores e where place puts it among the pane's entries.
func (q *Queue) add(ctx context.Context, p backend.PaneRef, e core.Entry, place func([]entryJSON, entryJSON) []entryJSON) (core.Entry, error) {
	var out core.Entry
	err := q.update(ctx, p, func(d *queueDoc) error {
		if err := core.ValidateAdd(entries(d.Entries), e.Text, q.s.o.Rules); err != nil {
			return err
		}
		id, err := q.s.nextID(ctx)
		if err != nil {
			return err
		}
		e.ID, e.State = id, core.EntryWaiting
		d.Entries = place(d.Entries, fromEntry(e))
		out = e
		return nil
	})
	return out, err
}

func (q *Queue) read(dir string) (queueDoc, error) {
	var d queueDoc
	_, err := load(filepath.Join(dir, queueFile), &d)
	return d, err
}

func (q *Queue) List(_ context.Context, p backend.PaneRef) ([]core.Entry, error) {
	dir, err := q.s.paneDir(p)
	if err != nil {
		return nil, err
	}
	d, err := q.read(dir)
	return entries(d.Entries), err
}

type paneQueue struct {
	pane backend.PaneRef
	doc  queueDoc
}

// all reads every pane's queue, sorted by pane. A pane that cannot be read is
// left out and named in the error, which comes with the others.
func (q *Queue) all() ([]paneQueue, error) {
	dirs, err := q.s.paneDirs()
	if err != nil {
		return nil, err
	}
	var out []paneQueue
	var bad []error
	for _, dir := range dirs {
		m, ok, err := readMeta(dir)
		if err != nil {
			bad = append(bad, unreadable(err))
			continue
		}
		if !ok {
			continue
		}
		d, err := q.read(dir)
		if err != nil {
			bad = append(bad, unreadable(err))
			continue
		}
		out = append(out, paneQueue{m.Pane.ref(), d})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].pane, out[j].pane
		return a.Host < b.Host || a.Host == b.Host && a.Pane < b.Pane
	})
	return out, errors.Join(bad...)
}

// noEntry is the error for an id no readable pane holds: an unreadable pane
// may hold it.
func noEntry(readErr error) error {
	if readErr != nil {
		return readErr
	}
	return store.ErrNoEntry
}

// find locates the pane holding entry id, as first recorded.
func (q *Queue) find(id string) (backend.PaneRef, error) {
	all, err := q.all()
	for _, pq := range all {
		for _, e := range pq.doc.Entries {
			if e.ID == id {
				return pq.pane, nil
			}
		}
	}
	return backend.PaneRef{}, noEntry(err)
}

func (q *Queue) Find(_ context.Context, id string) (backend.PaneRef, core.Entry, *store.Finished, error) {
	all, err := q.all()
	for _, pq := range all {
		for _, e := range pq.doc.Entries {
			if e.ID == id {
				return pq.pane, e.entry(), nil, nil
			}
		}
	}
	for _, pq := range all {
		for _, f := range pq.doc.Finished {
			if f.ID == id {
				fin := f.finished()
				return pq.pane, core.Entry{}, &fin, nil
			}
		}
	}
	return backend.PaneRef{}, core.Entry{}, nil, noEntry(err)
}

// change applies fn to entry id's slot under its pane's lock.
func (q *Queue) change(ctx context.Context, id string, fn func(d *queueDoc, i int) error) (backend.PaneRef, error) {
	p, err := q.find(id)
	if err != nil {
		return backend.PaneRef{}, err
	}
	err = q.update(ctx, p, func(d *queueDoc) error {
		for i, e := range d.Entries {
			if e.ID == id {
				return fn(d, i)
			}
		}
		return store.ErrNoEntry // removed since find
	})
	return p, err
}

func (q *Queue) Finished(_ context.Context, p backend.PaneRef) ([]store.Finished, error) {
	dir, err := q.s.paneDir(p)
	if err != nil {
		return nil, err
	}
	d, err := q.read(dir)
	if err != nil {
		return nil, err
	}
	out := make([]store.Finished, len(d.Finished))
	for i, f := range d.Finished {
		out[i] = f.finished()
	}
	return out, nil
}

func (q *Queue) Remove(ctx context.Context, id string, how store.Outcome, at time.Time) (backend.PaneRef, core.Entry, error) {
	var got core.Entry
	p, err := q.change(ctx, id, func(d *queueDoc, i int) error {
		got = d.Entries[i].entry()
		d.Entries = append(d.Entries[:i], d.Entries[i+1:]...)
		d.Finished = append(d.Finished, finishedJSON{ID: got.ID, Outcome: how, QueuedAt: got.QueuedAt, TypedAt: got.TypedAt, At: at})
		if n := len(d.Finished) - q.s.o.Rules.QueueEntries; n > 0 {
			d.Finished = d.Finished[n:]
		}
		return nil
	})
	if err != nil {
		return backend.PaneRef{}, core.Entry{}, err
	}
	return p, got, nil
}

func (q *Queue) Update(ctx context.Context, e core.Entry) error {
	_, err := q.change(ctx, e.ID, func(d *queueDoc, i int) error { d.Entries[i] = fromEntry(e); return nil })
	return err
}

func (q *Queue) Claim(ctx context.Context, e core.Entry) error {
	_, err := q.change(ctx, e.ID, func(d *queueDoc, i int) error {
		if d.Entries[i].State != core.EntryWaiting {
			return store.ErrNotWaiting
		}
		d.Entries[i] = fromEntry(e)
		return nil
	})
	return err
}

func (q *Queue) ListAll(context.Context) ([]store.PaneEntry, error) {
	all, err := q.all()
	var out []store.PaneEntry
	for _, pq := range all {
		for _, e := range pq.doc.Entries {
			out = append(out, store.PaneEntry{Pane: pq.pane, Entry: e.entry()})
		}
	}
	return out, err
}

func (q *Queue) Drop(ctx context.Context, p backend.PaneRef) error {
	return dropFile(ctx, q.s, p, queueFile)
}

// dropFile removes one of a pane's files; a pane that was never written is not an error.
func dropFile(ctx context.Context, s *Store, p backend.PaneRef, name string) error {
	dir, err := s.paneDir(p)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return s.withPane(ctx, p, func(dir string) error {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
}

var _ store.QueueStore = (*Queue)(nil)
