package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var wantDone = map[core.State]bool{"done": true}

// event is something the watcher or the agent does at an offset from the
// start of a wait.
type event struct {
	at time.Duration
	do func(at time.Time)
}

type waitRig struct {
	t     *testing.T
	be    *fake.Fake
	clock *clock.Fake
	queue *memory.Queue
	w     Waiter
}

func newWaitRig(t *testing.T) *waitRig {
	cfg := config.Defaults()
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	be := fake.New()
	be.AddPane(pane, "worker", 7)
	r := &waitRig{t: t, be: be, clock: clock.NewFake(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)), queue: memory.NewQueue(cfg.Rules())}
	r.w = Waiter{Backend: be, Adapters: reg, Queue: r.queue, Clock: r.clock, Poll: cfg.Timing.Poll.Std(), Rules: cfg.Rules()}
	return r
}

func (r *waitRig) state(s string, at time.Time) {
	r.be.SetStatus(pane, &backend.StatusRecord{App: "claude-code", State: s, OwnerPID: 7, UpdatedAt: at})
}

func (r *waitRig) add() string {
	e, err := r.queue.Add(context.Background(), pane, core.Entry{Text: "x", QueuedAt: r.clock.Now()})
	if err != nil {
		r.t.Fatal(err)
	}
	return e.ID
}

func (r *waitRig) typed(id string, at time.Time) {
	_, e, _, err := r.queue.Find(context.Background(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.queue.Claim(context.Background(), e.MarkTyped(at)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *waitRig) taken(id string, at time.Time) {
	if _, _, err := r.queue.Remove(context.Background(), id, store.Taken, at); err != nil {
		r.t.Fatal(err)
	}
}

// run calls wait, moving the clock by step while a timer is pending. Each
// event is applied before the move that reaches its time, so the poll at that
// time sees it. It returns how far the clock moved.
func (r *waitRig) run(step time.Duration, events []event, wait func() error) (time.Duration, error) {
	r.t.Helper()
	start, next := r.clock.Now(), 0
	errc := make(chan error, 1)
	go func() { errc <- wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-errc:
			return r.clock.Now().Sub(start), err
		default:
		}
		if time.Now().After(deadline) {
			r.t.Fatal("the wait did not finish")
		}
		if r.clock.Pending() > 0 {
			to := r.clock.Now().Add(step).Sub(start)
			for ; next < len(events) && events[next].at <= to; next++ {
				events[next].do(start.Add(events[next].at))
			}
			r.clock.Advance(step)
		}
		time.Sleep(time.Millisecond)
	}
}

// hung never answers a status read until its context ends, as a hung Rex would.
type hung struct{ *fake.Fake }

func (h hung) Status(ctx context.Context, _ backend.PaneRef) (*backend.StatusRecord, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestAHungInspectionEndsAtTheDeadline(t *testing.T) {
	r := newWaitRig(t)
	r.w.Backend = hung{r.be}
	timeout := 2 * time.Second
	took, err := r.run(r.w.Poll/5, nil, func() error {
		_, err := r.w.WaitState(context.Background(), pane, wantDone, timeout)
		return err
	})
	var to *WaitTimeout
	if !errors.As(err, &to) || took > timeout {
		t.Fatalf("returned %v after %v, want a timeout at %v", err, took, timeout)
	}
}

func TestEntryWaitTimesOutBeforeThePaneAnswered(t *testing.T) {
	r := newWaitRig(t)
	r.w.Backend = hung{r.be}
	id := r.add()
	_, err := r.run(r.w.Poll, nil, func() error {
		_, err := r.w.WaitEntry(context.Background(), id, wantDone, 2*time.Second)
		return err
	})
	var to *WaitTimeout
	if !errors.As(err, &to) || to.Msg != "timed out before the pane answered" {
		t.Fatalf("%v", err)
	}
}

// A record written before the entry was typed is the turn before's: it must
// not count as this turn starting, nor as this turn ending.
func TestEntryWaitIgnoresARecordOlderThanTheTyping(t *testing.T) {
	t.Run("seen while the entry is queued", func(t *testing.T) {
		r := newWaitRig(t)
		r.state("idle", r.clock.Now())
		id := r.add()
		res, took := r.waitEntry(id, []event{
			{time.Second, func(at time.Time) { r.typed(id, at) }},
			// A done the turn before sent late, after the typing.
			{1500 * time.Millisecond, func(at time.Time) { r.state("done", at) }},
			{2 * time.Second, func(at time.Time) { r.taken(id, at) }},
			{3 * time.Second, func(at time.Time) { r.state("working", at) }},
			{4 * time.Second, func(at time.Time) { r.state("done", at) }},
		})
		if res.State != "done" || took < 4*time.Second {
			t.Fatalf("%+v at %v, want done at 4s", res, took)
		}
	})
	t.Run("the wait starts once the entry is taken", func(t *testing.T) {
		r := newWaitRig(t)
		r.state("done", r.clock.Now())
		id := r.add()
		r.clock.Advance(time.Second)
		r.typed(id, r.clock.Now())
		r.clock.Advance(time.Second)
		r.taken(id, r.clock.Now())
		res, took := r.waitEntry(id, []event{
			{time.Second, func(at time.Time) { r.state("working", at) }},
			{2 * time.Second, func(at time.Time) { r.state("done", at) }},
		})
		if res.State != "done" || took < 2*time.Second {
			t.Fatalf("%+v at %v, want done at 2s", res, took)
		}
	})
}

// Only an entry typed after this one ends its turn: one typed at the same
// instant does not.
func TestEntryWaitIgnoresAnEntryTypedAtTheSameTime(t *testing.T) {
	for _, otherTaken := range []bool{false, true} {
		r := newWaitRig(t)
		r.state("done", r.clock.Now())
		id, other := r.add(), r.add()
		r.clock.Advance(time.Second)
		r.typed(id, r.clock.Now())
		r.typed(other, r.clock.Now())
		r.clock.Advance(time.Second)
		r.taken(id, r.clock.Now())
		if otherTaken {
			r.taken(other, r.clock.Now())
		}
		res, took := r.waitEntry(id, []event{
			{time.Second, func(at time.Time) { r.state("working", at) }},
			{2 * time.Second, func(at time.Time) { r.state("done", at) }},
		})
		if res.Rec == nil || took < 2*time.Second {
			t.Fatalf("other taken %v: %+v at %v, want this turn's done at 2s", otherTaken, res, took)
		}
	}
}

func (r *waitRig) waitEntry(id string, events []event) (EntryResult, time.Duration) {
	r.t.Helper()
	var res EntryResult
	took, err := r.run(r.w.Poll, events, func() error {
		var err error
		res, err = r.w.WaitEntry(context.Background(), id, wantDone, 0)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return res, took
}
