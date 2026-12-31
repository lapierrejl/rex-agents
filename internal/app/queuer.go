package app

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Queuer adds to this machine's queues and lists them.
type Queuer struct {
	Rules   core.Rules
	Backend backend.Backend
	Queue   store.QueueStore
	Clock   clock.Clock
	// Names is this machine's name now for each machine with these host ids
	// that it can name, as remote.Directory.Names gives it.
	Names func(ctx context.Context, ids []string) map[string]string
}

// QueueRow is a queued entry with its pane's id and label; Label is "" when
// Rex gave none.
type QueueRow struct {
	Entry       core.Entry
	Pane, Label string
}

// Add queues text for ref, from the caller. It fails with the store's error,
// such as core.ErrQueueFull.
func (q Queuer) Add(ctx context.Context, ref backend.PaneRef, from Caller, text string) (core.Entry, error) {
	return q.Queue.Add(ctx, ref, q.entry(from, text))
}

// AddFirst is Add with the entry put at the head of the pane's queue.
func (q Queuer) AddFirst(ctx context.Context, ref backend.PaneRef, from Caller, text string) (core.Entry, error) {
	return q.Queue.AddFirst(ctx, ref, q.entry(from, text))
}

func (q Queuer) entry(from Caller, text string) core.Entry {
	e := core.Entry{Text: text, By: from.By(q.Rules), QueuedAt: q.Clock.Now()}
	if from.Received != nil {
		e.ByHostID = from.Received.From.ID
	}
	return e
}

// Rows is every pane's entries, in the store's order. With
// store.ErrUnreadablePane the rows are those of the panes that could be read.
func (q Queuer) Rows(ctx context.Context) ([]QueueRow, error) {
	all, err := q.Queue.ListAll(ctx)
	if err != nil && !errors.Is(err, store.ErrUnreadablePane) {
		return nil, err
	}
	return q.rows(ctx, all), err
}

// RowsAt is queue ls for l, a pane here: its entries, or every pane's when
// l names none, as -w @THIS-MACHINE does. A pane not found is a *PaneError.
func (q Queuer) RowsAt(ctx context.Context, loc Locator, l Located) ([]QueueRow, error) {
	if l.Query == "" {
		return q.Rows(ctx)
	}
	f, err := loc.Find(ctx, l)
	if err != nil {
		return nil, &PaneError{err}
	}
	return q.rowsOf(ctx, f.Ref)
}

// rowsOf is ref's entries, read from that pane alone.
func (q Queuer) rowsOf(ctx context.Context, ref backend.PaneRef) ([]QueueRow, error) {
	entries, err := q.Queue.List(ctx, ref)
	if err != nil {
		return nil, err
	}
	all := make([]store.PaneEntry, len(entries))
	for i, e := range entries {
		all[i] = store.PaneEntry{Pane: ref, Entry: e}
	}
	return q.rows(ctx, all), nil
}

// rows is all as shown. The queue is local, so Rex is asked only for the
// labels.
func (q Queuer) rows(ctx context.Context, all []store.PaneEntry) []QueueRow {
	labels := map[string]string{}
	if panes, err := q.Backend.ListPanes(ctx); err == nil {
		for _, p := range panes {
			labels[p.Ref.Pane] = p.Label
		}
	}
	rows := []QueueRow{}
	for _, pe := range all {
		rows = append(rows, QueueRow{Entry: pe.Entry, Pane: pe.Pane.Pane, Label: labels[pe.Pane.Pane]})
	}
	return q.shown(ctx, rows)
}

// shown is rows with each entry queued from a machine known by id shown by
// this machine's name for it now; the others keep the By stored.
func (q Queuer) shown(ctx context.Context, rows []QueueRow) []QueueRow {
	return core.Renamed(rows, func(r QueueRow) string { return r.Entry.ByHostID }, q.renamed,
		func(ids []string) map[string]string { return q.Names(ctx, ids) })
}

// renamed is r with its By on the machine called name here now.
func (q Queuer) renamed(r QueueRow, name string) QueueRow {
	if label, _, split := core.SplitHost(r.Entry.By); split {
		r.Entry.By = core.SenderName(label, name, r.Entry.ByHostID, q.Rules)
	}
	return r
}

// QueuedWaitJSON is the result of a queue --wait --json run on another
// machine: the wait's JSON reply from there, with the id of the entry queued
// there added. ok is false when the wait failed there or its reply is not a
// JSON object, which is then shown as it came.
func QueuedWaitJSON(reply remote.Reply, id string) (out map[string]any, ok bool) {
	if reply.Exit != 0 {
		return nil, false
	}
	if err := json.Unmarshal([]byte(reply.Stdout), &out); err != nil || out == nil {
		return nil, false
	}
	out["id"] = id
	return out, true
}
