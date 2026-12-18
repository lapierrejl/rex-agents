package app

import (
	"context"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
)

// Enqueue is queue for a pane here: add the text, then wake what delivers it.
type Enqueue struct {
	Queuer Queuer
	// Wake makes sure a watcher runs to deliver the entry.
	Wake func(context.Context)
}

// Add queues text for ref from from and wakes the watcher.
func (q Enqueue) Add(ctx context.Context, ref backend.PaneRef, from Caller, text string) (core.Entry, error) {
	return q.woken(ctx)(q.Queuer.Add(ctx, ref, from, text))
}

// AddFirst is Add with the entry put at the head of the pane's queue.
func (q Enqueue) AddFirst(ctx context.Context, ref backend.PaneRef, from Caller, text string) (core.Entry, error) {
	return q.woken(ctx)(q.Queuer.AddFirst(ctx, ref, from, text))
}

// woken wakes the watcher once an entry has been added.
func (q Enqueue) woken(ctx context.Context) func(core.Entry, error) (core.Entry, error) {
	return func(e core.Entry, err error) (core.Entry, error) {
		if err == nil {
			q.Wake(ctx)
		}
		return e, err
	}
}

// QueueWait is queue --wait for a pane here: queue the text, then wait for
// the turn it starts.
type QueueWait struct {
	Enqueue Enqueue
	Waiter  Waiter
}

// Run queues text for ref from from, hands the entry to queued, and then
// waits as Waiter.WaitEntry does for the turn it starts.
func (q QueueWait) Run(ctx context.Context, ref backend.PaneRef, from Caller, text string, want map[core.State]bool, timeout time.Duration, queued func(core.Entry)) (core.Entry, EntryResult, error) {
	e, err := q.Enqueue.Add(ctx, ref, from, text)
	if err != nil {
		return e, EntryResult{}, err
	}
	queued(e)
	res, err := q.Waiter.WaitEntry(ctx, e.ID, want, timeout)
	return e, res, err
}
