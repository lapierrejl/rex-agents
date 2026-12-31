package watcher_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/deliver"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
	"github.com/lapierrejl/rex-agents/internal/watcher"
	"github.com/lapierrejl/rex-agents/internal/wire"
)

var bg = context.Background()

var (
	p1   = backend.PaneRef{Host: "local", Session: "s", Pane: "block:p1"}
	p2   = backend.PaneRef{Host: "local", Session: "s", Pane: "block:p2"}
	orch = backend.PaneRef{Host: "local", Session: "s", Pane: "block:orch"}
)

// ctl is a fake backend whose event stream, ping and listing a test controls.
type ctl struct {
	*fake.Fake
	mu          sync.Mutex
	events      chan backend.Event
	eventsCalls int
	eventTimes  []time.Time
	pingFails   int
	pingTimes   []time.Time
	listErr     error
	statusErr   map[backend.PaneRef]error
	statusCalls int
	clk         clock.Clock
	// onKey runs after each key press, so a test can make a dialog clear.
	onKey func(backend.PaneRef)
}

func (c *ctl) SendKey(ctx context.Context, p backend.PaneRef, keys ...string) error {
	if err := c.Fake.SendKey(ctx, p, keys...); err != nil {
		return err
	}
	c.mu.Lock()
	f := c.onKey
	c.mu.Unlock()
	if f != nil {
		f(p)
	}
	return nil
}

func (c *ctl) Status(ctx context.Context, p backend.PaneRef) (*backend.StatusRecord, error) {
	c.mu.Lock()
	err := c.statusErr[p]
	c.statusCalls++
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return c.Fake.Status(ctx, p)
}

func (c *ctl) failStatus(p backend.PaneRef, err error) {
	c.mu.Lock()
	if c.statusErr == nil {
		c.statusErr = map[backend.PaneRef]error{}
	}
	if err == nil {
		delete(c.statusErr, p)
	} else {
		c.statusErr[p] = err
	}
	c.mu.Unlock()
}

func (c *ctl) connectTimes() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Time(nil), c.eventTimes...)
}

func (c *ctl) setListErr(err error) { c.mu.Lock(); c.listErr = err; c.mu.Unlock() }

func (c *ctl) statusCount() int { c.mu.Lock(); defer c.mu.Unlock(); return c.statusCalls }

func (c *ctl) Events(context.Context) (<-chan backend.Event, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.eventsCalls++
	c.eventTimes = append(c.eventTimes, c.clk.Now())
	c.events = make(chan backend.Event, 64)
	return c.events, nil
}

func (c *ctl) Ping(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pingTimes = append(c.pingTimes, c.clk.Now())
	if c.pingFails > 0 {
		c.pingFails--
		return errors.New("rex is down")
	}
	return nil
}

func (c *ctl) ListPanes(ctx context.Context) ([]backend.PaneInfo, error) {
	c.mu.Lock()
	err := c.listErr
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return c.Fake.ListPanes(ctx)
}

func (c *ctl) emit(e backend.Event) {
	c.mu.Lock()
	ch := c.events
	c.mu.Unlock()
	ch <- e
}

func (c *ctl) disconnect() {
	c.mu.Lock()
	ch := c.events
	c.mu.Unlock()
	ch <- backend.Event{Kind: backend.Disconnected, Err: errors.New("rex events exited")}
	close(ch)
}

func (c *ctl) calls() (events int, pings []time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.eventsCalls, append([]time.Time(nil), c.pingTimes...)
}

type rig struct {
	t       *testing.T
	cfg     config.Config
	clk     *clock.Fake
	be      *ctl
	mail    *memory.Mail
	queue   *memory.Queue
	marks   *memory.Marks
	changes chan backend.PaneRef
	reg     *agent.Registry
	d       *deliver.Deliverer
	audit   *auditLog
	pruned  atomic.Int32
	log     *logSink
	w       *watcher.Watcher
	cancel  context.CancelFunc
	done    chan struct{}
}

type auditLog struct {
	mu      sync.Mutex
	l       []deliver.Typed
	ctxErrs []error
}

func (a *auditLog) add(c context.Context, t deliver.Typed) {
	a.mu.Lock()
	a.l, a.ctxErrs = append(a.l, t), append(a.ctxErrs, c.Err())
	a.mu.Unlock()
}

func (a *auditLog) ctxErr() []error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]error(nil), a.ctxErrs...)
}

func (a *auditLog) all() []deliver.Typed {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]deliver.Typed(nil), a.l...)
}

type logSink struct {
	mu sync.Mutex
	t  *testing.T
	on bool
}

func (l *logSink) f(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.on {
		l.t.Logf(format, args...)
	}
}

func screen(t *testing.T, name string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile("../backend/rex/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

func newRig(t *testing.T) *rig { return newRigWith(t, nil) }

func newRigWith(t *testing.T, tune func(*config.Config)) *rig {
	t.Helper()
	cfg := config.Defaults()
	cfg.Rex.ReconnectMax = config.Duration(4 * time.Second)
	if tune != nil {
		tune(&cfg)
	}
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	r := &rig{
		t: t, cfg: cfg, clk: clk, be: &ctl{Fake: fake.New(), clk: clk},
		mail: memory.NewMail(), queue: memory.NewQueue(cfg.Rules()), marks: memory.NewMarks(),
		changes: make(chan backend.PaneRef, 16), audit: &auditLog{}, log: &logSink{t: t, on: true}, reg: reg,
	}
	for _, p := range []backend.PaneRef{p1, p2, orch} {
		r.be.AddPane(p, p.Pane, 100)
		r.be.SetScreen(p, screen(t, "claude_ready.vt"))
		r.setState(p, "idle", -time.Minute)
	}
	r.d = &deliver.Deliverer{
		Backend: r.be, Mail: r.mail, Queue: r.queue, Marks: r.marks, Clock: clk, Rules: cfg.Rules(), Machines: alone(cfg),
		Hints: wire.Hints(reg, r.be), Submit: wire.Submit(reg, r.be), Audit: r.audit.add,
		AuditGate: func(context.Context, deliver.Gated) {}, Logf: func(string, ...any) {},
	}
	r.w = watcher.New(r.opts())
	return r
}

// alone is the directory of a machine that lists no other.
func alone(cfg config.Config) remote.Directory {
	return remote.Directory{Config: cfg, Hosts: &remote.Fake{}, Routes: &remote.MemoryRoutes{}}
}

func (r *rig) opts() watcher.Options {
	cfg := r.cfg
	return watcher.Options{
		Backend: r.be, Deliver: r.d, Queue: r.queue, Mail: r.mail, Changes: changesFn(r.changes), Clock: r.clk,
		Prune:  func(context.Context) ([]backend.PaneRef, error) { r.pruned.Add(1); return nil, nil },
		Known:  func(context.Context) ([]backend.PaneRef, error) { return nil, nil },
		Outbox: noHeld{}, OutboxRetry: cfg.Timing.OutboxRetry.Std(), OutboxRetryMax: cfg.Timing.OutboxRetryMax.Std(),
		Exclusive: func() (func(), error) { return func() {}, nil },
		Started:   func(context.Context) error { return nil },
		Dialogs:   func(context.Context, backend.PaneRef) (bool, error) { return false, nil },
		Poll:      cfg.Timing.Poll.Std(), PruneEvery: cfg.Timing.Prune.Std(),
		ReconnectMin: cfg.Rex.ReconnectMin.Std(), ReconnectMax: cfg.Rex.ReconnectMax.Std(),
		ErrorRetry: cfg.Timing.ErrorRetry.Std(), ShutdownGrace: cfg.Timing.ShutdownGrace.Std(),
		Log: r.log.f,
	}
}

// noHeld is an outbox that never holds mail.
type noHeld struct{}

func (noHeld) Held(context.Context) ([]store.HeldFor, error) { return nil, nil }
func (noHeld) Round(context.Context, store.HeldFor) (outbox.RoundResult, error) {
	return outbox.RoundResult{}, nil
}

type changesFn chan backend.PaneRef

func (c changesFn) Changes(context.Context) <-chan backend.PaneRef { return c }

var _ store.Changes = changesFn(nil)

func (r *rig) setState(p backend.PaneRef, state string, ago time.Duration) {
	r.be.SetStatus(p, &backend.StatusRecord{App: "claude-code", State: state, UpdatedAt: r.clk.Now().Add(ago), OwnerPID: 100})
}

func (r *rig) start() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(bg)
	r.cancel, r.done = cancel, make(chan struct{})
	go func() { defer close(r.done); _ = r.w.Run(ctx) }()
	r.t.Cleanup(r.stop)
	eventually(r.t, "the watcher subscribes", func() bool { n, _ := r.be.calls(); return n >= 1 })
}

func (r *rig) stop() {
	if r.cancel == nil {
		return
	}
	r.cancel()
	// A stopping watcher waits for a submit in flight, which waits on the fake
	// clock: move it until the grace runs out.
	for done := false; !done; {
		select {
		case <-r.done:
			done = true
		case <-time.After(5 * time.Millisecond):
			r.clk.Advance(r.cfg.Timing.ShutdownGrace.Std())
		}
	}
	r.cancel = nil
	r.log.mu.Lock()
	r.log.on = false
	r.log.mu.Unlock()
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// quiet gives the watcher's goroutines time to do anything they are going to.
func quiet() { time.Sleep(60 * time.Millisecond) }

func (r *rig) enqueue(p backend.PaneRef, text string) core.Entry {
	e, err := r.queue.Add(bg, p, core.Entry{Text: text, QueuedAt: r.clk.Now()})
	if err != nil {
		r.t.Fatal(err)
	}
	r.changes <- p
	return e
}

func (r *rig) mailTo(p backend.PaneRef, label string) {
	if _, err := r.mail.Send(bg, p, store.Message{From: store.Sender{Pane: orch, Label: label}, Subject: "s", Body: "b", SentAt: r.clk.Now()}); err != nil {
		r.t.Fatal(err)
	}
	r.changes <- p
}

func (r *rig) typed(p backend.PaneRef) []string {
	var out []string
	for _, s := range r.be.SentText() {
		if s.Pane == p {
			out = append(out, s.Text)
		}
	}
	return out
}

func (r *rig) enters(p backend.PaneRef) int {
	n := 0
	for _, k := range r.be.SentKeys() {
		if k.Pane == p && k.Key == backend.KeyEnter {
			n++
		}
	}
	return n
}

// advance moves the fake clock; due timers wake their panes.
func (r *rig) advance(d time.Duration) { r.clk.Advance(d) }

func TestQueuedEntryIsTypedSubmittedAndRemovedWhenTaken(t *testing.T) {
	r := newRig(t)
	r.start()
	e := r.enqueue(p1, "do the thing")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	if got := r.typed(p1)[0]; got != "do the thing" {
		t.Fatalf("typed %q", got)
	}
	if r.enters(p1) != 0 {
		t.Fatal("Enter waits for the adapter's submit delay")
	}
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "submitted", func() bool { return r.enters(p1) == 1 })

	r.setState(p1, "working", 0)
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	eventually(t, "removed as taken", func() bool { es, _ := r.queue.List(bg, p1); return len(es) == 0 })
	a := r.audit.all()
	if len(a) != 1 || a[0].EntryID != e.ID || a[0].State != "idle" || !a[0].Submitted || a[0].Verdict() != "submitted" {
		t.Fatalf("%+v", a)
	}
}

func TestOnePanesSubmitDelayDoesNotDelayAnother(t *testing.T) {
	r := newRig(t)
	r.start()
	r.enqueue(p1, "one")
	eventually(t, "p1 typed", func() bool { return len(r.typed(p1)) == 1 })
	// p1 is now inside its SubmitDelay. p2 must be typed without the clock moving.
	r.enqueue(p2, "two")
	eventually(t, "p2 typed while p1 waits", func() bool { return len(r.typed(p2)) == 1 })
	if r.enters(p1)+r.enters(p2) != 0 {
		t.Fatal("neither delay has run out")
	}
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "both submitted", func() bool { return r.enters(p1) == 1 && r.enters(p2) == 1 })
}

func TestBurstOfMessagesGivesOneWake(t *testing.T) {
	r := newRig(t)
	r.start()
	for i := 0; i < 5; i++ {
		r.mailTo(p1, "orch")
	}
	quiet()
	if len(r.typed(p1)) != 0 {
		t.Fatalf("typed before the grace period: %q", r.typed(p1))
	}
	r.advance(r.cfg.Timing.MailGrace.Std())
	eventually(t, "wake typed", func() bool { return len(r.typed(p1)) == 1 })
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "wake submitted", func() bool { return r.enters(p1) == 1 })
	r.advance(time.Minute)
	quiet()
	if got := r.typed(p1); len(got) != 1 || got[0] == "" {
		t.Fatalf("one wake for the burst: %q", got)
	}
	if want := "You have 5 unread messages from orch."; r.typed(p1)[0][:len(want)] != want {
		t.Fatalf("%q", r.typed(p1)[0])
	}
}

func TestADraftHoldsTheQueueUntilItIsGone(t *testing.T) {
	r := newRig(t)
	r.be.SetScreen(p1, screen(t, "claude_typed.vt"))
	r.start()
	r.enqueue(p1, "after the draft")
	for i := 0; i < 5; i++ {
		quiet()
		r.advance(r.cfg.Timing.Poll.Std())
	}
	if len(r.typed(p1)) != 0 {
		t.Fatalf("typed over a draft: %q", r.typed(p1))
	}
	r.be.SetScreen(p1, screen(t, "claude_ready.vt"))
	eventually(t, "typed once the draft is gone", func() bool {
		r.advance(r.cfg.Timing.Poll.Std())
		return len(r.typed(p1)) == 1
	})
}

func TestBlockedPaneIsNeverTyped(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "blocked", -time.Minute)
	r.start()
	r.enqueue(p1, "no")
	r.mailTo(p1, "orch")
	r.advance(time.Minute)
	quiet()
	if len(r.typed(p1)) != 0 || r.enters(p1) != 0 {
		t.Fatalf("typed into a blocked pane: %q", r.typed(p1))
	}
}

func TestClosedPaneDropsItsQueueAndClosesItsMailbox(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "blocked", -time.Minute) // nothing gets typed
	r.start()
	r.enqueue(p1, "x")
	r.mailTo(p1, "orch")
	_ = r.marks.Update(bg, p1, func(core.Marks) (core.Marks, error) { return core.Marks{NoticeMark: 1}, nil })
	quiet()
	r.be.emit(backend.Event{Kind: backend.PaneClosed, Pane: p1})
	eventually(t, "queue dropped", func() bool { es, _ := r.queue.List(bg, p1); return len(es) == 0 })
	eventually(t, "mailbox closed", func() bool {
		_, err := r.mail.Send(bg, p1, store.Message{Body: "late"})
		return errors.Is(err, store.ErrUndeliverable)
	})
	if m, _ := r.marks.Get(bg, p1); m.NoticeMark != 0 {
		t.Fatal("marks dropped")
	}
}

func TestReconnectBacksOffThenResyncsAndResubscribes(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "working", 0) // an entry waits behind a working pane
	r.start()
	r.enqueue(p1, "after the outage")
	quiet()

	r.be.pingFails = 3
	r.be.disconnect()
	min := r.cfg.Rex.ReconnectMin.Std()
	// The prune and outbox loops hold one timer each all along; the reconnect
	// sleep is the third.
	asleep := func() { t.Helper(); eventually(t, "reconnect asleep", func() bool { return r.clk.Pending() == 3 }) }
	step := func(d time.Duration, wantPings int) {
		t.Helper()
		asleep()
		r.advance(d)
		eventually(t, "ping", func() bool { _, p := r.be.calls(); return len(p) == wantPings })
	}
	asleep()
	t0 := r.clk.Now()
	step(min, 1)   // 1s
	step(2*min, 2) // 2s
	step(4*min, 3) // 4s, then capped
	step(4*min, 4) // 4s: answers
	events, pings := r.be.calls()
	if events != 2 {
		t.Fatalf("resubscribed %d times", events)
	}
	for i, want := range []time.Duration{min, 3 * min, 7 * min, 11 * min} {
		if got := pings[i].Sub(t0); got != want {
			t.Errorf("ping %d at +%s, want +%s", i+1, got, want)
		}
	}
	// Back up: the resync wakes the pane, which now rests, and the entry is typed.
	r.setState(p1, "idle", -time.Minute)
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	eventually(t, "typed after reconnect", func() bool { return len(r.typed(p1)) == 1 })
}

func TestAPaneIsClosedOnlyAfterAFullListingSucceeds(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "working", 0)
	r.start()
	r.enqueue(p1, "x")
	r.mailTo(p1, "orch")
	quiet()

	// p1 closes while Rex is away, and the listing fails after it returns.
	_ = r.be.ClosePane(bg, p1)
	r.be.mu.Lock()
	r.be.listErr = errors.New("listing failed")
	r.be.mu.Unlock()
	r.be.disconnect()
	min := r.cfg.Rex.ReconnectMin.Std()
	for i := 0; i < 3; i++ {
		eventually(t, "waiting", func() bool { return r.clk.Pending() > 0 })
		r.advance(4 * min)
		quiet()
	}
	if es, _ := r.queue.List(bg, p1); len(es) != 1 {
		t.Fatalf("a failed listing closes nothing: %+v", es)
	}
	if _, err := r.mail.Send(bg, p1, store.Message{Body: "ok"}); err != nil {
		t.Fatalf("mailbox still open: %v", err)
	}

	r.be.mu.Lock()
	r.be.listErr = nil
	r.be.mu.Unlock()
	eventually(t, "closed after a full listing", func() bool {
		r.advance(4 * min)
		es, _ := r.queue.List(bg, p1)
		return len(es) == 0
	})
	if _, err := r.mail.Send(bg, p1, store.Message{Body: "late"}); !errors.Is(err, store.ErrUndeliverable) {
		t.Fatalf("mailbox closed: %v", err)
	}
}

func TestRecoverOnStartStallsADeliveringEntryAndNeverRetypesIt(t *testing.T) {
	r := newRig(t)
	e := r.enqueue(p1, "half typed")
	<-r.changes
	e = e.MarkTyped(r.clk.Now())
	if err := r.queue.Update(bg, e); err != nil {
		t.Fatal(err)
	}
	r.changes <- p1
	r.start()
	eventually(t, "stalled", func() bool {
		es, _ := r.queue.List(bg, p1)
		return len(es) == 1 && es[0].State == core.EntryStalled
	})
	r.advance(time.Minute)
	quiet()
	if len(r.typed(p1)) != 0 {
		t.Fatalf("retyped: %q", r.typed(p1))
	}
}

func TestPruneRunsAtStartAndOnItsTimer(t *testing.T) {
	r := newRig(t)
	r.start()
	eventually(t, "pruned at start", func() bool { return r.pruneCount() == 1 })
	eventually(t, "waiting", func() bool { return r.clk.Pending() > 0 })
	r.advance(r.cfg.Timing.Prune.Std())
	eventually(t, "pruned on the timer", func() bool { return r.pruneCount() == 2 })
}

func (r *rig) pruneCount() int { return int(r.pruned.Load()) }

// held is an Exclusive that one watcher at a time can take.
func held() func() (func(), error) {
	var taken atomic.Bool
	return func() (func(), error) {
		if taken.Swap(true) {
			return nil, errors.New("another watcher is running")
		}
		return func() { taken.Store(false) }, nil
	}
}

func TestASecondWatcherOnTheSameStateIsRefused(t *testing.T) {
	r := newRig(t)
	excl := held()
	o := r.opts()
	o.Exclusive = excl
	r.w = watcher.New(o)
	r.start()
	other := watcher.New(o)
	if err := other.Run(bg); err == nil || err.Error() != "another watcher is running" {
		t.Fatalf("second Run = %v", err)
	}
}

func TestStartedRunsOnceAfterTheLockIsTaken(t *testing.T) {
	r := newRig(t)
	var events []string
	var mu sync.Mutex
	note := func(e string) { mu.Lock(); events = append(events, e); mu.Unlock() }
	o := r.opts()
	o.Exclusive = func() (func(), error) { note("lock"); return func() {}, nil }
	o.Started = func(context.Context) error { note("started"); return nil }
	r.w = watcher.New(o)
	r.start()
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(events, []string{"lock", "started"}) {
		t.Fatalf("calls = %q", events)
	}
}

func TestStartedIsNotCalledWhenTheLockIsRefused(t *testing.T) {
	r := newRig(t)
	var started atomic.Int32
	o := r.opts()
	o.Exclusive = func() (func(), error) { return nil, errors.New("another watcher is running") }
	o.Started = func(context.Context) error { started.Add(1); return nil }
	if err := watcher.New(o).Run(bg); err == nil {
		t.Fatal("Run without the lock succeeded")
	}
	if n := started.Load(); n != 0 {
		t.Fatalf("Started called %d times", n)
	}
}

func TestAStartedErrorIsLoggedAndTheWatcherRuns(t *testing.T) {
	r := newRig(t)
	var mu sync.Mutex
	var logged []string
	o := r.opts()
	o.Log = func(format string, args ...any) {
		mu.Lock()
		logged = append(logged, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	o.Started = func(context.Context) error { return errors.New("disk full") }
	r.w = watcher.New(o)
	r.start() // returns once the watcher has subscribed to events
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(logged, func(l string) bool { return strings.Contains(l, "disk full") }) {
		t.Fatalf("logged %q", logged)
	}
}

// Without the lock, the store alone must keep two typers from typing twice.
func TestTwoWatchersWithoutTheLockTypeAQueuedEntryOnce(t *testing.T) {
	r := newRig(t)
	r.start()
	d2 := &deliver.Deliverer{
		Backend: r.be, Mail: r.mail, Queue: r.queue, Marks: r.marks, Clock: r.clk, Rules: r.cfg.Rules(), Machines: alone(r.cfg),
		Hints: wire.Hints(r.reg, r.be), Submit: wire.Submit(r.reg, r.be),
		Audit: func(context.Context, deliver.Typed) {}, AuditGate: func(context.Context, deliver.Gated) {}, Logf: func(string, ...any) {},
	}
	ch2 := make(chan backend.PaneRef, 16)
	o := r.opts()
	o.Deliver, o.Changes = d2, changesFn(ch2)
	w2 := watcher.New(o)
	ctx2, cancel2 := context.WithCancel(bg)
	done2 := make(chan struct{})
	go func() { defer close(done2); _ = w2.Run(ctx2) }()
	defer func() {
		cancel2()
		for done := false; !done; {
			select {
			case <-done2:
				done = true
			case <-time.After(5 * time.Millisecond):
				r.clk.Advance(r.cfg.Timing.ShutdownGrace.Std())
			}
		}
	}()

	r.enqueue(p1, "only once")
	ch2 <- p1
	eventually(t, "typed", func() bool { return len(r.typed(p1)) >= 1 })
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	r.advance(time.Minute)
	quiet()
	if got := r.typed(p1); len(got) != 1 {
		t.Fatalf("typed %q", got)
	}
}

func TestGracefulStopLetsASubmitInFlightFinish(t *testing.T) {
	r := newRig(t)
	r.start()
	r.enqueue(p1, "finish me")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	r.cancel() // SIGTERM: the text is typed, Enter is a submit delay away
	quiet()
	select {
	case <-r.done:
		t.Fatal("Run returned with a submit still in flight")
	default:
	}
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "Run returns after the submit", func() bool {
		select {
		case <-r.done:
			return true
		default:
			return false
		}
	})
	if r.enters(p1) != 1 {
		t.Fatalf("Enter pressed %d times", r.enters(p1))
	}
	if es, _ := r.queue.List(bg, p1); len(es) != 1 || es[0].State != core.EntryDelivering {
		t.Fatalf("a submitted entry is delivering, not stalled: %+v", es)
	}
	if a := r.audit.all(); len(a) != 1 || !a[0].Submitted {
		t.Fatalf("%+v", a)
	}
	r.cancel = nil
}

func TestShutdownGraceBoundsTheWait(t *testing.T) {
	r := newRigWith(t, func(c *config.Config) {
		c.Timing.SubmitDelay = config.Duration(10 * time.Second)
		c.Timing.ShutdownGrace = config.Duration(2 * time.Second)
	})
	r.start()
	r.enqueue(p1, "too slow")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	r.cancel()
	quiet()
	r.advance(time.Second) // inside the grace: still waiting
	select {
	case <-r.done:
		t.Fatal("Run returned before the grace ran out")
	default:
	}
	r.advance(time.Second)
	eventually(t, "Run returns at the grace", func() bool {
		select {
		case <-r.done:
			return true
		default:
			return false
		}
	})
	if r.enters(p1) != 0 {
		t.Fatal("Enter pressed after the grace ran out")
	}
	if es, _ := r.queue.List(bg, p1); len(es) != 1 || es[0].State != core.EntryStalled {
		t.Fatalf("%+v", es)
	}
	if a := r.audit.all(); len(a) != 1 || a[0].Submitted || r.audit.ctxErr()[0] != nil {
		t.Fatalf("the typing is audited with a live context: %+v %v", a, r.audit.ctxErr())
	}
	r.cancel = nil
}

func TestPanesKnownToTheStoresAreClosedByTheFirstResync(t *testing.T) {
	r := newRig(t)
	gone := backend.PaneRef{Host: "local", Session: "s", Pane: "block:gone"}
	r.mailTo(gone, "orch")
	<-r.changes // the watcher is not told: it must find the pane in the store
	if _, err := r.queue.Add(bg, gone, core.Entry{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	o := r.opts()
	o.Changes = changesFn(make(chan backend.PaneRef))
	o.Known = func(context.Context) ([]backend.PaneRef, error) { return []backend.PaneRef{gone, p2}, nil }
	r.w = watcher.New(o)
	r.start()
	eventually(t, "queue dropped", func() bool { es, _ := r.queue.List(bg, gone); return len(es) == 0 })
	if _, err := r.mail.Send(bg, gone, store.Message{Body: "late"}); !errors.Is(err, store.ErrUndeliverable) {
		t.Fatalf("mailbox closed: %v", err)
	}
	if s, _ := r.mail.Summary(bg, p2); s.Closed {
		t.Fatal("p2 is live")
	}
}

func TestACloseEventForAPaneOnlyTheStoreKnowsStillCloses(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "working", 0)
	r.mailTo(p1, "orch")
	<-r.changes
	o := r.opts()
	o.Changes = changesFn(make(chan backend.PaneRef))
	o.Known = func(context.Context) ([]backend.PaneRef, error) { return []backend.PaneRef{p1}, nil }
	r.w = watcher.New(o)
	r.start()
	r.be.emit(backend.Event{Kind: backend.PaneClosed, Pane: p1})
	eventually(t, "mailbox closed", func() bool {
		_, err := r.mail.Send(bg, p1, store.Message{Body: "late"})
		return errors.Is(err, store.ErrUndeliverable)
	})
}

// "No such pane" from one call is not proof: only a listing that succeeds and
// lacks the pane closes it.
func TestNoSuchPaneFromStatusAloneClosesNothing(t *testing.T) {
	r := newRig(t)
	r.start()
	r.enqueue(p1, "x")
	r.mailTo(p1, "orch")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	// Pretend it never got that far: stalled entries are not retried, so use p2.
	r.enqueue(p2, "y")
	r.be.failStatus(p2, fmt.Errorf("%w: block:p2", backend.ErrNoPane))
	r.mailTo(p2, "orch")
	calls := r.be.statusCount()

	check := func(why string) {
		t.Helper()
		for i := 0; i < 3; i++ {
			quiet()
			r.advance(r.cfg.Timing.ErrorRetry.Std())
		}
		if r.be.statusCount() == calls {
			t.Fatalf("%s: the watcher never looked at p2", why)
		}
		if es, _ := r.queue.List(bg, p2); len(es) != 1 {
			t.Fatalf("%s: queue dropped: %+v", why, es)
		}
		if _, err := r.mail.Send(bg, p2, store.Message{Body: "ok"}); err != nil {
			t.Fatalf("%s: mailbox closed: %v", why, err)
		}
	}
	check("the listing still holds the pane")
	r.be.setListErr(errors.New("listing failed"))
	check("the listing fails")

	r.be.setListErr(nil)
	_ = r.be.ClosePane(bg, p2)
	eventually(t, "closed once the listing lacks it", func() bool {
		r.advance(r.cfg.Timing.ErrorRetry.Std())
		es, _ := r.queue.List(bg, p2)
		return len(es) == 0
	})
}

func TestBackoffCarriesOverWhilePingAnswersButTheResyncFails(t *testing.T) {
	r := newRig(t)
	r.start()
	r.be.setListErr(errors.New("listing failed"))
	r.be.disconnect()
	t0 := r.clk.Now()
	asleep := func(n int) {
		t.Helper()
		eventually(t, "asleep", func() bool { return r.clk.Pending() == 3 && len(r.be.connectTimes()) == n })
	}
	min := r.cfg.Rex.ReconnectMin.Std()
	asleep(1)
	for i, step := range []time.Duration{min, 2 * min, 4 * min, 4 * min} {
		r.advance(step)
		asleep(i + 2)
	}
	times := r.be.connectTimes()
	for i, want := range []time.Duration{0, min, 3 * min, 7 * min, 11 * min} {
		if got := times[i].Sub(t0); got != want {
			t.Errorf("connection attempt %d at +%s, want +%s", i+1, got, want)
		}
	}
	// A full resync resets it.
	r.be.setListErr(nil)
	r.advance(4 * min)
	eventually(t, "connected", func() bool { return len(r.be.connectTimes()) == 6 && r.clk.Pending() == 2 })
	quiet()
	r.be.disconnect()
	eventually(t, "asleep after the next drop", func() bool { return r.clk.Pending() == 3 })
	before := len(r.be.connectTimes())
	r.advance(min)
	eventually(t, "back at the minimum", func() bool { return len(r.be.connectTimes()) > before })
}

func TestAPaneErrorRetriesOnItsOwnKey(t *testing.T) {
	r := newRigWith(t, func(c *config.Config) { c.Timing.ErrorRetry = config.Duration(3 * time.Second) })
	r.start()
	r.be.failStatus(p1, errors.New("rex hiccup"))
	r.enqueue(p1, "x")
	eventually(t, "first try", func() bool { return r.be.statusCount() > 0 })
	quiet()
	n := r.be.statusCount()
	r.advance(r.cfg.Rex.ReconnectMin.Std() * 2) // past the reconnect pause, short of the retry
	quiet()
	if r.be.statusCount() != n {
		t.Fatal("retried on the reconnect pause")
	}
	r.advance(time.Second)
	eventually(t, "retry after error_retry", func() bool { return r.be.statusCount() > n })
}

func TestWorkersExistOnlyWhileAPaneHasSomethingToDo(t *testing.T) {
	r := newRig(t)
	r.start()
	for i := 0; i < 3; i++ {
		for _, p := range []backend.PaneRef{p1, p2, orch} {
			r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p})
		}
	}
	eventually(t, "no workers left", func() bool { return r.w.Workers() == 0 })
	ghost := backend.PaneRef{Host: "local", Session: "s", Pane: "block:ghost"}
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: ghost})
	eventually(t, "a pane that never was has none either", func() bool { return r.w.Workers() == 0 })
}

func (r *rig) returned() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// After a graceful stop the entry is submitted but still delivering on disk.
// The restart stalls it; the turn that has ended since proves it was taken.
func TestGracefulStopAfterSubmitThenRestartRemovesTheEntryAndRetypesNothing(t *testing.T) {
	r := newRig(t)
	r.start()
	r.enqueue(p1, "taken before the stop")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	r.cancel()
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "Run returned", r.returned)
	if es, _ := r.queue.List(bg, p1); len(es) != 1 || es[0].State != core.EntryDelivering || r.enters(p1) != 1 {
		t.Fatalf("submitted and delivering expected: %+v, %d Enters", es, r.enters(p1))
	}

	// The turn runs and ends while no watcher is up.
	r.advance(3 * time.Second)
	r.setState(p1, "working", 0)
	r.advance(2 * time.Second)
	r.setState(p1, "done", 0)
	r.advance(time.Second)

	r.w = watcher.New(r.opts())
	r.start()
	eventually(t, "removed as taken late", func() bool { es, _ := r.queue.List(bg, p1); return len(es) == 0 })
	r.advance(time.Minute)
	quiet()
	if got := r.typed(p1); len(got) != 1 {
		t.Fatalf("typed again: %q", got)
	}
}

func TestAStalledEntryWithOnlyAnOlderDoneRecordStaysStalled(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "done", -time.Minute) // the pane finished a turn before the typing
	e := r.enqueue(p1, "stuck in the box")
	<-r.changes
	stalled := e.MarkTyped(r.clk.Now())
	stalled.State = core.EntryStalled
	if err := r.queue.Update(bg, stalled); err != nil {
		t.Fatal(err)
	}
	r.changes <- p1
	r.start()
	r.advance(time.Minute)
	quiet()
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	quiet()
	if es, _ := r.queue.List(bg, p1); len(es) != 1 || es[0].State != core.EntryStalled {
		t.Fatalf("%+v", es)
	}
	if len(r.typed(p1)) != 0 {
		t.Fatalf("typed %q", r.typed(p1))
	}
	// A turn that ends after the typing does clear it.
	r.setState(p1, "working", 0)
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	eventually(t, "cleared by newer evidence", func() bool { es, _ := r.queue.List(bg, p1); return len(es) == 0 })
}

// A turn that runs and ends before the worker reads the status again: only the
// events saw it go working.
func TestATurnSeenOnlyInEventsIsTaken(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "done", -time.Minute)
	r.start()
	r.enqueue(p1, "fast turn")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "submitted", func() bool { return r.enters(p1) == 1 })
	quiet()

	working := &backend.StatusRecord{App: "claude-code", State: "working", UpdatedAt: r.clk.Now(), OwnerPID: 100}
	r.advance(300 * time.Millisecond)
	r.setState(p1, "done", 0)
	done, _ := r.be.Status(bg, p1)
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1, Status: working})
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1, Status: done})
	quiet()
	r.advance(r.cfg.Timing.StallWindow.Std())
	quiet()
	if es, _ := r.queue.List(bg, p1); len(es) != 0 {
		t.Fatalf("not removed as taken: %+v", es)
	}
	if got := r.typed(p1); len(got) != 1 {
		t.Fatalf("typed %q", got)
	}
}

// A reconnect may have lost the event that ended a turn, so the last event
// before it says nothing about the next: a done record written again after
// the typing is no sign the text was taken.
func TestAnEventLostInADisconnectDoesNotTakeTheNextEntry(t *testing.T) {
	r := newRig(t)
	r.setState(p1, "done", -time.Minute)
	r.start()
	r.enqueue(p1, "first")
	eventually(t, "first typed", func() bool { return len(r.typed(p1)) == 1 })
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "first submitted", func() bool { return r.enters(p1) == 1 })
	quiet()
	r.setState(p1, "working", 0)
	working, _ := r.be.Status(bg, p1)
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1, Status: working})
	eventually(t, "first taken", func() bool { es, _ := r.queue.List(bg, p1); return len(es) == 0 })
	r.be.disconnect()
	r.advance(time.Second)
	r.setState(p1, "done", 0)
	eventually(t, "reconnected", func() bool { r.advance(r.cfg.Rex.ReconnectMin.Std()); n, _ := r.be.calls(); return n == 2 })
	quiet()

	r.advance(r.cfg.Timing.Rest.Std())
	r.enqueue(p1, "left in the box")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 2 })
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	eventually(t, "submitted", func() bool { return r.enters(p1) == 2 })
	quiet()
	r.advance(time.Second)
	r.setState(p1, "done", 0)
	again, _ := r.be.Status(bg, p1)
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1, Status: again})
	quiet()
	r.advance(r.cfg.Timing.StallWindow.Std())
	quiet()
	if es, _ := r.queue.List(bg, p1); len(es) != 1 || es[0].State != core.EntryStalled {
		t.Fatalf("want the entry stalled: %+v", es)
	}
}

func TestNothingIsTypedWhenNoInputBoxIsFound(t *testing.T) {
	r := newRig(t)
	r.be.SetScreen(p1, rex.ParseVT("no prompt here\r\n"))
	r.start()
	r.enqueue(p1, "do the thing")
	quiet()
	if got := r.typed(p1); len(got) != 0 {
		t.Fatalf("typed %q with no input box found", got)
	}
}

// heldAt waits for the held pane's next look to be set wait from now.
func (r *rig) heldAt(wait time.Duration) {
	r.t.Helper()
	at := r.clk.Now().Add(wait)
	eventually(r.t, fmt.Sprintf("the next look in %s", wait), func() bool { return r.clk.HasTimerAt(at) })
}

func TestAHeldPaneIsLookedAtLessAndLessOften(t *testing.T) {
	r := newRig(t)
	r.be.SetScreen(p1, screen(t, "claude_typed.vt"))
	r.start()
	r.enqueue(p1, "do the thing")
	quiet()
	poll := r.cfg.Timing.Poll.Std()
	r.heldAt(poll)

	wait := poll
	for _, next := range []time.Duration{2 * poll, 4 * poll, 8 * poll, 16 * poll, 16 * poll} {
		calls := r.be.statusCount()
		r.advance(wait)
		r.heldAt(next)
		if n := r.be.statusCount() - calls; n != 1 {
			t.Fatalf("a held pass read the status %d times, want 1", n)
		}
		wait = next
	}

	// An event looks at once and starts the waits again.
	calls := r.be.statusCount()
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	r.heldAt(poll)
	if r.be.statusCount() == calls {
		t.Fatal("the event did not look at the pane")
	}
	r.advance(poll)
	r.heldAt(2 * poll)

	r.be.SetScreen(p1, screen(t, "claude_ready.vt"))
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	eventually(t, "typed once the draft is gone", func() bool { return len(r.typed(p1)) == 1 })
}

func TestBackingOffDoesNotDelayAStall(t *testing.T) {
	r := newRig(t)
	r.start()
	r.enqueue(p1, "do the thing")
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	stallAt := r.clk.Now().Add(r.cfg.Timing.StallWindow.Std())
	r.be.SetScreen(p1, screen(t, "claude_typed.vt"))
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	poll := r.cfg.Timing.Poll.Std()
	for _, wait := range []time.Duration{poll, 2 * poll, 4 * poll, 8 * poll} {
		r.heldAt(wait)
		r.advance(wait)
	}
	eventually(t, "a look when the stall window ends", func() bool { return r.clk.HasTimerAt(stallAt) })
}

func TestATypingStartsTheHeldWaitsAgain(t *testing.T) {
	r := newRig(t)
	r.be.SetScreen(p1, screen(t, "claude_typed.vt"))
	r.start()
	r.enqueue(p1, "do the thing")
	quiet()
	poll := r.cfg.Timing.Poll.Std()
	r.heldAt(poll)
	r.advance(poll)
	r.heldAt(2 * poll)
	// The draft goes with no event, then another is begun during the submit.
	r.be.SetScreen(p1, screen(t, "claude_ready.vt"))
	r.advance(2 * poll)
	eventually(t, "typed", func() bool { return len(r.typed(p1)) == 1 })
	r.be.SetScreen(p1, screen(t, "claude_typed.vt"))
	r.advance(r.cfg.Timing.SubmitDelay.Std())
	r.heldAt(poll)
}

// heldPane starts a watcher on a pane whose draft holds a queued entry, with
// dialogs as its look for a dialog when not nil.
func heldPane(t *testing.T, dialogs func(context.Context, backend.PaneRef) (bool, error)) *rig {
	t.Helper()
	r := newRig(t)
	if dialogs != nil {
		o := r.opts()
		o.Dialogs = dialogs
		r.w = watcher.New(o)
	}
	r.be.SetScreen(p1, screen(t, "claude_typed.vt"))
	r.start()
	r.enqueue(p1, "do the thing")
	quiet()
	r.heldAt(r.cfg.Timing.Poll.Std())
	return r
}

// run moves the clock in small steps, so that timers due at different times
// each get their own look.
func (r *rig) run(d time.Duration) {
	for ; d > 0; d -= 10 * time.Millisecond {
		r.advance(10 * time.Millisecond)
		time.Sleep(time.Millisecond)
	}
}

func TestEventsOnAHeldPaneDoNotAddLooks(t *testing.T) {
	r := heldPane(t, nil)
	for range 5 {
		r.run(70 * time.Millisecond)
		r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
		time.Sleep(5 * time.Millisecond)
	}
	r.run(8 * time.Second)
	calls := r.be.statusCount()
	r.run(16 * time.Second)
	if n := r.be.statusCount() - calls; n != 4 {
		t.Fatalf("%d looks in 16 s, want 4", n)
	}
}

func TestAnEventDuringAPassStartsTheHeldWaitsAgain(t *testing.T) {
	var block atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	r := heldPane(t, func(context.Context, backend.PaneRef) (bool, error) {
		if block.CompareAndSwap(true, false) {
			entered <- struct{}{}
			<-release
		}
		return false, nil
	})
	r.advance(100 * time.Millisecond)
	calls := r.be.statusCount()
	block.Store(true)
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	<-entered
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	quiet()
	close(release)
	eventually(t, "both looks", func() bool { return r.be.statusCount() == calls+2 })
	quiet()
	poll := r.cfg.Timing.Poll.Std()
	if !r.clk.HasTimerAt(r.clk.Now().Add(poll)) {
		t.Fatalf("the look for the second event did not wait %s", poll)
	}
}

func TestAHeldWaitDoesNotPutOffTheDialogRetry(t *testing.T) {
	r := heldPane(t, func(_ context.Context, p backend.PaneRef) (bool, error) {
		if p != p1 {
			return false, nil
		}
		return false, errors.New("rex is busy")
	})
	poll, retry := r.cfg.Timing.Poll.Std(), r.cfg.Timing.ErrorRetry.Std()
	for _, next := range []time.Duration{2 * poll, 4 * poll} {
		r.advance(next / 2)
		r.heldAt(next)
	}
	r.advance(4 * poll)
	// The held wait is now 8 polls, longer than the retry.
	r.heldAt(retry)
}

func TestAHeldPanesWorkerEndsWithItsWork(t *testing.T) {
	for name, end := range map[string]func(*rig){
		"queue emptied": func(r *rig) {
			es, _ := r.queue.List(bg, p1)
			if _, _, err := r.queue.Remove(bg, es[0].ID, store.Removed, r.clk.Now()); err != nil {
				r.t.Fatal(err)
			}
			r.changes <- p1
		},
		"pane closed": func(r *rig) { r.be.emit(backend.Event{Kind: backend.PaneClosed, Pane: p1}) },
	} {
		t.Run(name, func(t *testing.T) {
			r := heldPane(t, nil)
			at := r.clk.Now().Add(r.cfg.Timing.Poll.Std())
			if r.w.Workers() != 1 {
				t.Fatalf("%d workers while held, want 1", r.w.Workers())
			}
			end(r)
			eventually(t, "no worker and no look set", func() bool { return r.w.Workers() == 0 && !r.clk.HasTimerAt(at) })
		})
	}
}
