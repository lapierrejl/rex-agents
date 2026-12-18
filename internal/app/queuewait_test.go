package app

import (
	"context"
	"errors"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/core"
)

func (r *waitRig) enqueue(wakes *int) Enqueue {
	return Enqueue{
		Queuer: Queuer{Rules: r.w.Rules, Backend: r.be, Queue: r.queue, Clock: r.clock},
		Wake:   func(context.Context) { *wakes++ },
	}
}

func TestEnqueueWakesTheWatcherOnlyForAnEntryItAdded(t *testing.T) {
	r := newWaitRig(t)
	wakes := 0
	q := r.enqueue(&wakes)
	if _, err := q.Add(context.Background(), pane, Caller{}, ""); !errors.Is(err, core.ErrEmptyEntry) || wakes != 0 {
		t.Fatalf("a refused entry: %v, %d wakes", err, wakes)
	}
	e, err := q.Add(context.Background(), pane, Caller{}, "go")
	if err != nil || wakes != 1 {
		t.Fatalf("%v, %d wakes", err, wakes)
	}
	if es, _ := r.queue.List(context.Background(), pane); len(es) != 1 || es[0].ID != e.ID {
		t.Fatalf("%+v", es)
	}
}

func TestQueueWaitReportsTheEntryBeforeItWaits(t *testing.T) {
	r := newWaitRig(t)
	r.state("blocked", r.clock.Now())
	wakes := 0
	var queued []string
	e, res, err := QueueWait{Enqueue: r.enqueue(&wakes), Waiter: r.w}.Run(context.Background(), pane, Caller{}, "go",
		map[core.State]bool{"blocked": true}, 0, func(e core.Entry) { queued = append(queued, e.ID) })
	if err != nil || len(queued) != 1 || queued[0] != e.ID || wakes != 1 {
		t.Fatalf("%v, queued %v, %d wakes", err, queued, wakes)
	}
	if res.State != "blocked" || res.Entry != "waiting" {
		t.Fatalf("%+v", res)
	}
	if _, _, err := (QueueWait{Enqueue: r.enqueue(&wakes), Waiter: r.w}).Run(context.Background(), pane, Caller{}, "", nil, 0,
		func(core.Entry) { t.Fatal("a refused entry was reported queued") }); !errors.Is(err, core.ErrEmptyEntry) {
		t.Fatalf("%v", err)
	}
}
