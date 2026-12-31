// Package watcher is the long-running loop: Rex events and store changes in,
// deliver.Advance per pane out. Each pane has its own worker, so one pane's
// SubmitDelay never delays another.
package watcher

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/deliver"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// maxHeldWait is the longest a held pane waits for its next look.
const maxHeldWait = 4 * time.Second

type Options struct {
	Backend backend.Backend
	Deliver *deliver.Deliverer
	Queue   store.QueueStore
	Mail    store.MailStore
	// Changes reports panes a CLI call wrote to.
	Changes store.Changes
	// Known lists the panes the stores hold anything for, so the watcher can
	// close the ones that went away while it was down.
	Known func(context.Context) ([]backend.PaneRef, error)
	// Prune removes expired pane directories and returns the panes.
	Prune func(context.Context) ([]backend.PaneRef, error)
	// Outbox is held mail for other machines, retried apart from the Rex
	// connection. OutboxRetry and OutboxRetryMax bound the delay
	// between one host's rounds.
	Outbox                      Outbox
	OutboxRetry, OutboxRetryMax time.Duration
	// Exclusive takes the lock that keeps a second watcher off the same state;
	// the release function runs when Run returns.
	Exclusive func() (release func(), err error)
	// Started runs once Exclusive has succeeded, before anything else. Its
	// error is logged and the watcher carries on.
	Started func(context.Context) error
	Clock   clock.Clock
	// Dialogs is looked at on every wake before anything is typed: it answers
	// a dialog the config says to answer and reports whether it did.
	Dialogs func(context.Context, backend.PaneRef) (bool, error)

	// Poll is how soon a pane held by the draft guard is first looked at again;
	// each look that finds it still held doubles the wait, up to maxHeldWait.
	// PruneEvery is timing.prune. ReconnectMin and ReconnectMax bound the
	// backoff after Rex goes away. ErrorRetry is the pause before a pane is
	// tried again after a store or backend error. ShutdownGrace is how long a
	// stopping watcher lets an in-flight submit finish.
	Poll, PruneEvery, ReconnectMin, ReconnectMax, ErrorRetry, ShutdownGrace time.Duration

	// Log receives errors and notable events.
	Log func(format string, args ...any)
}

type Watcher struct {
	o Options

	mu sync.Mutex
	// run ends when the watcher is told to stop: no new step starts after it.
	// work outlives it by ShutdownGrace, so a submit in flight can finish.
	run, work context.Context
	workers   map[backend.PaneKey]*worker
	// tracked are the panes with a mailbox or queue in the store: the ones to
	// close when they are gone.
	tracked map[backend.PaneKey]backend.PaneRef
	wg      sync.WaitGroup
}

func New(o Options) *Watcher {
	return &Watcher{o: o, workers: map[backend.PaneKey]*worker{}, tracked: map[backend.PaneKey]backend.PaneRef{}}
}

// Run blocks until ctx ends. It never returns because Rex is gone: it waits
// for the server and starts again. When ctx ends it starts no new step, lets a
// submit in flight finish for up to ShutdownGrace, and returns.
func (w *Watcher) Run(ctx context.Context) error {
	release, err := w.o.Exclusive()
	if err != nil {
		return err
	}
	defer release()
	if err := w.o.Started(ctx); err != nil {
		w.o.Log("record the watcher's status: %v", err)
	}
	work, cancelWork := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelWork()
	w.mu.Lock()
	w.run, w.work = ctx, work
	w.mu.Unlock()

	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		select {
		case <-ctx.Done():
		case <-stopped:
			return
		}
		t := w.o.Clock.AfterFunc(w.o.ShutdownGrace, cancelWork)
		<-stopped
		t.Stop()
	}()
	defer w.wg.Wait()

	if err := w.o.Deliver.Recover(ctx); err != nil {
		return fmt.Errorf("recover: %w", err)
	}
	if err := w.seed(ctx); err != nil {
		return fmt.Errorf("list the panes in the store: %w", err)
	}
	w.wg.Add(3)
	go w.forwardChanges(ctx, w.o.Changes.Changes(ctx))
	go w.pruneLoop(ctx)
	go w.outboxLoop(ctx)
	pause := w.o.ReconnectMin
	for ctx.Err() == nil {
		conn, cancel := context.WithCancel(ctx)
		w.o.Deliver.ForgetEvents()
		events, err := w.o.Backend.Events(conn)
		if err == nil {
			err = w.resync(ctx)
		}
		if err == nil {
			pause = w.o.ReconnectMin
			err = w.consume(ctx, events)
		}
		cancel()
		if ctx.Err() != nil {
			break
		}
		w.o.Log("rex connection lost: %v", err)
		pause = w.reconnect(ctx, pause)
	}
	return nil
}

// seed marks every pane the stores hold anything for, so a pane that closed
// while the watcher was down is found by the first resync, and a close event
// for one is not missed.
func (w *Watcher) seed(ctx context.Context) error {
	refs, err := w.o.Known(ctx)
	switch {
	case errors.Is(err, store.ErrUnreadablePane):
		w.o.Log("list the panes in the store: %v", err)
	case err != nil:
		return err
	}
	for _, ref := range refs {
		if sum, err := w.o.Mail.Summary(ctx, ref); err == nil && !sum.Closed {
			w.track(ref)
		}
	}
	return nil
}

// consume handles events until the stream ends; the error says why.
func (w *Watcher) consume(ctx context.Context, events <-chan backend.Event) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e, ok := <-events:
			switch {
			case !ok:
				return errors.New("event stream closed")
			case e.Kind == backend.Disconnected:
				if e.Err != nil {
					return e.Err
				}
				return errors.New("disconnected")
			case e.Kind == backend.PaneClosed:
				w.closed(ctx, e.Pane)
			case e.Kind == backend.StatusChanged:
				w.o.Deliver.Observe(e.Pane, e.Status)
				w.kick(e.Pane)
			default:
				w.kick(e.Pane)
			}
		}
	}
}

// reconnect pings with a doubling pause until Rex answers or ctx ends. It
// returns the pause to use next, so the backoff carries over until a full
// resync succeeds.
func (w *Watcher) reconnect(ctx context.Context, pause time.Duration) time.Duration {
	for ctx.Err() == nil {
		if err := clock.Sleep(ctx, w.o.Clock, pause); err != nil {
			break
		}
		err := w.o.Backend.Ping(ctx)
		pause = min(pause*2, w.o.ReconnectMax)
		if err == nil {
			break
		}
		w.o.Log("rex does not answer: %v", err)
	}
	return pause
}

// resync lists every pane and wakes the ones with something pending. A tracked
// pane is closed only if this listing succeeded and does not hold it.
func (w *Watcher) resync(ctx context.Context) error {
	panes, err := w.o.Backend.ListPanes(ctx)
	if err != nil {
		return err
	}
	live := make(map[backend.PaneKey]bool, len(panes))
	for _, p := range panes {
		live[p.Ref.Key()] = true
	}
	w.mu.Lock()
	var gone []backend.PaneRef
	for k, ref := range w.tracked {
		if !live[k] {
			gone = append(gone, ref)
		}
	}
	for k, wk := range w.workers {
		if !live[k] {
			wk.stop()
			delete(w.workers, k)
		}
	}
	w.mu.Unlock()
	for _, ref := range gone {
		w.closed(ctx, ref)
	}
	for _, p := range panes {
		w.kick(p.Ref)
	}
	return nil
}

func (w *Watcher) forwardChanges(ctx context.Context, ch <-chan backend.PaneRef) {
	defer w.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case ref, ok := <-ch:
			if !ok {
				return
			}
			// A closed mailbox is the watcher's own doing: tracking it again
			// would close it again.
			if sum, err := w.o.Mail.Summary(ctx, ref); err == nil && sum.Closed {
				continue
			}
			w.track(ref)
			w.kick(ref)
		}
	}
}

func (w *Watcher) track(ref backend.PaneRef) {
	w.mu.Lock()
	w.tracked[ref.Key()] = ref
	w.mu.Unlock()
}

func (w *Watcher) pruneLoop(ctx context.Context) {
	defer w.wg.Done()
	for {
		pruned, err := w.o.Prune(ctx)
		if err != nil {
			w.o.Log("prune: %v", err)
		}
		w.mu.Lock()
		for _, p := range pruned {
			delete(w.tracked, p.Key())
		}
		w.mu.Unlock()
		if clock.Sleep(ctx, w.o.Clock, w.o.PruneEvery) != nil {
			return
		}
	}
}

// closed drops what is kept for a pane that is gone, if anything is.
func (w *Watcher) closed(ctx context.Context, ref backend.PaneRef) {
	w.mu.Lock()
	k := ref.Key()
	tracked, ok := w.tracked[k]
	delete(w.tracked, k)
	wk := w.workers[k]
	delete(w.workers, k)
	w.mu.Unlock()
	if wk != nil {
		wk.stop()
	}
	if !ok {
		return
	}
	if err := w.o.Deliver.PaneClosed(ctx, tracked); err != nil {
		w.o.Log("pane %s closed: %v", ref.Pane, err)
	}
}

// kick looks at the pane at once: something about it may have changed.
func (w *Watcher) kick(ref backend.PaneRef) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.run == nil || w.run.Err() != nil {
		return
	}
	k := ref.Key()
	wk := w.workers[k]
	if wk == nil {
		wk = newWorker(w, ref)
		w.workers[k] = wk
		w.wg.Add(1)
		go wk.loop()
	}
	wk.changed.Store(true)
	wk.signal()
}

// retire ends a worker that has nothing left to do: no kick came in meanwhile
// and no timer is set. It is checked under the lock kick takes, so none is lost.
func (w *Watcher) retire(k *worker) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(k.wake) > 0 || k.armed() {
		return false
	}
	if w.workers[k.ref.Key()] == k {
		delete(w.workers, k.ref.Key())
	}
	k.cancel()
	return true
}

// pending reports whether the pane has queued or unread text to deliver.
func (w *Watcher) pending(ctx context.Context, ref backend.PaneRef) (bool, error) {
	q, err := w.o.Queue.List(ctx, ref)
	if err != nil || len(q) > 0 {
		return len(q) > 0, err
	}
	s, err := w.o.Mail.Summary(ctx, ref)
	return len(s.Unread) > 0, err
}

type worker struct {
	w      *Watcher
	ref    backend.PaneRef
	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	// changed: a kick, not a timer, asked for the next pass.
	changed atomic.Bool
	// held is the wait the last pass set for a held pane, else 0. Only loop's
	// goroutine uses it.
	held time.Duration

	mu    sync.Mutex
	timer clock.Timer
	due   time.Time
}

func newWorker(w *Watcher, ref backend.PaneRef) *worker {
	ctx, cancel := context.WithCancel(w.work)
	return &worker{w: w, ref: ref, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
}

func (k *worker) signal() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

func (k *worker) stop() {
	k.cancel()
	k.disarm()
}

func (k *worker) disarm() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.timer != nil {
		k.timer.Stop()
		k.timer = nil
	}
}

func (k *worker) armed() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.timer != nil
}

// arm sets the pane's one timer to wake it at t, unless it is already set to
// wake it sooner.
func (k *worker) arm(t time.Time) {
	clk := k.w.o.Clock
	d := max(t.Sub(clk.Now()), 0)
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.timer != nil {
		if !t.Before(k.due) {
			return
		}
		k.timer.Stop()
	}
	k.due = t
	k.timer = clk.AfterFunc(d, k.signal)
}

func (k *worker) loop() {
	defer k.w.wg.Done()
	defer k.disarm()
	for {
		select {
		case <-k.ctx.Done():
			return
		case <-k.w.run.Done():
			return
		case <-k.wake:
		}
		// This pass sets the next look afresh.
		k.disarm()
		if k.changed.Swap(false) {
			k.held = 0
		}
		k.dialogs()
		k.settle()
		if k.w.retire(k) {
			return
		}
	}
}

// dialogs answers a trust dialog the pane shows. A failure is logged and the
// pane is looked at again after the error pause: the dialog may still be up.
func (k *worker) dialogs() {
	o := k.w.o
	accepted, err := o.Dialogs(k.ctx, k.ref)
	switch {
	case errors.Is(err, app.ErrTrustStays):
		// Pressing the same keys again would not help; the next event may.
		k.w.o.Log("pane %s: trust dialog: %v", k.ref.Pane, err)
	case err != nil && k.ctx.Err() == nil && !errors.Is(err, backend.ErrNoPane):
		k.w.o.Log("pane %s: trust dialog: %v", k.ref.Pane, err)
		k.arm(o.Clock.Now().Add(o.ErrorRetry))
	case accepted:
		k.w.o.Log("pane %s: accepted the trust dialog", k.ref.Pane)
	}
}

// settle advances the pane until it has nothing more to do now, then sets the
// time to look again. A stop that arrives mid-step lets that step finish.
func (k *worker) settle() {
	o := k.w.o
	last := k.held
	k.held = 0
	for k.ctx.Err() == nil && k.w.run.Err() == nil {
		more, err := k.w.pending(k.ctx, k.ref)
		if err != nil {
			k.fail(err)
			return
		}
		if !more {
			return
		}
		k.w.track(k.ref)
		out, err := o.Deliver.Advance(k.ctx, k.ref)
		if err != nil {
			if k.ctx.Err() != nil {
				return
			}
			if errors.Is(err, backend.ErrNoPane) && k.confirmGone() {
				return
			}
			k.w.o.Log("pane %s: %v", k.ref.Pane, err)
			if !out.Acted {
				k.arm(o.Clock.Now().Add(o.ErrorRetry))
				return
			}
		}
		switch {
		case out.Acted:
			last = 0
			continue
		case out.Held:
			wait := o.Poll
			if last > 0 {
				wait = max(o.Poll, min(2*last, maxHeldWait))
			}
			k.held = wait
			at := o.Clock.Now().Add(wait)
			// A delivering entry's stall check is not put off by the backoff.
			if !out.Recheck.IsZero() && out.Recheck.Before(at) {
				at = out.Recheck
			}
			k.arm(at)
		case !out.Recheck.IsZero():
			k.arm(out.Recheck)
		}
		return
	}
}

func (k *worker) fail(err error) {
	k.w.o.Log("pane %s: %v", k.ref.Pane, err)
	k.arm(k.w.o.Clock.Now().Add(k.w.o.ErrorRetry))
}

// confirmGone closes the pane only if a full listing succeeds and no longer
// holds it: a status call that says "no such pane" is not enough on its own.
func (k *worker) confirmGone() bool {
	panes, err := k.w.o.Backend.ListPanes(k.ctx)
	if err != nil {
		return false
	}
	for _, p := range panes {
		if p.Ref.Key() == k.ref.Key() {
			return false
		}
	}
	k.w.closed(k.w.work, k.ref)
	return true
}
