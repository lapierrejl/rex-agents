package deliver_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/coretest"
	"github.com/lapierrejl/rex-agents/internal/deliver"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var (
	ctx  = context.Background()
	pane = backend.PaneRef{Host: "local", Session: "s", Pane: "p1"}
	orch = backend.PaneRef{Host: "local", Session: "s", Pane: "p0"}
)

// hookBackend runs a function on a chosen Status call, so a test can change
// the pane between a decision and the re-read that guards the typing.
type hookBackend struct {
	*fake.Fake
	calls  int
	onCall int
	hook   func()

	diesAfterSend bool
	sendErr       error
	// sendLost fails the send before the text reaches the pane.
	sendLost error
}

func (h *hookBackend) Status(c context.Context, p backend.PaneRef) (*backend.StatusRecord, error) {
	h.calls++
	if h.hook != nil && h.calls == h.onCall {
		h.hook()
	}
	return h.Fake.Status(c, p)
}

// crash is what a test panics with to stand for the watcher dying.
type crash struct{}

func (h *hookBackend) SendText(c context.Context, p backend.PaneRef, text string) error {
	if h.sendLost != nil {
		return h.sendLost
	}
	if err := h.Fake.SendText(c, p, text); err != nil {
		return err
	}
	if h.diesAfterSend {
		panic(crash{})
	}
	if h.sendErr != nil {
		return h.sendErr
	}
	return nil
}

type rig struct {
	t     *testing.T
	clock *clock.Fake
	be    *hookBackend
	mail  *memory.Mail
	queue *memory.Queue
	marks *memory.Marks
	d     *deliver.Deliverer
	m     *machines
	audit []deliver.Typed
}

// machines is deliver.Machines for tests: a name is looked up as
// remote.Directory does, over its fake host list; ids, this machine's own id
// and the names shown are the test's.
type machines struct {
	remote.Directory
	byID map[string]remote.Machine
	own  string
	// self is an id Whereabouts finds as this machine, as Directory does
	// when a label points at this machine's own server.
	self  string
	shown map[string]string
	// named counts the calls to Names.
	named int
}

func (m *machines) Whereabouts(_ context.Context, id string) (remote.Whereabouts, error) {
	if id != "" && id == m.self {
		return remote.Whereabouts{Place: remote.Found, Machine: remote.Machine{ID: id, Self: true}}, nil
	}
	if mach, ok := m.byID[id]; ok {
		return remote.Whereabouts{Place: remote.Found, Machine: mach}, nil
	}
	return remote.Whereabouts{Place: remote.Absent}, nil
}

func (m *machines) OwnID(context.Context) (string, error) { return m.own, nil }

func (m *machines) Names(_ context.Context, ids []string) map[string]string {
	m.named++
	out := map[string]string{}
	for _, id := range ids {
		if n, ok := m.shown[id]; ok {
			out[id] = n
		}
	}
	return out
}

func newRig(t *testing.T) *rig {
	rules := config.Defaults().Rules()
	r := &rig{
		t: t, clock: clock.NewFake(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)),
		be: &hookBackend{Fake: fake.New()}, mail: memory.NewMail(), queue: memory.NewQueue(rules), marks: memory.NewMarks(),
	}
	r.be.AddPane(pane, "worker", 100)
	r.m = &machines{Directory: remote.Directory{Config: config.Defaults(), Hosts: &remote.Fake{}, Routes: &remote.MemoryRoutes{}}}
	r.d = r.deliverer(rules)
	r.d.Audit = func(_ context.Context, a deliver.Typed) { r.audit = append(r.audit, a) }
	return r
}

// deliverer is a Deliverer over the rig's stores that presses Enter at once
// and records nothing.
func (r *rig) deliverer(rules core.Rules) *deliver.Deliverer {
	return &deliver.Deliverer{
		Backend: r.be, Mail: r.mail, Queue: r.queue, Marks: r.marks, Clock: r.clock, Rules: rules, Machines: r.m,
		Hints: func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
			return deliver.Hints{}, nil
		},
		Submit: deliver.Submit{
			Delay:         func(context.Context, backend.PaneRef) (time.Duration, error) { return 0, nil },
			ScreenBlocked: func(context.Context, backend.PaneRef) (bool, error) { return false, nil },
		},
		Audit:     func(context.Context, deliver.Typed) {},
		AuditGate: func(context.Context, deliver.Gated) {},
		Logf:      func(string, ...any) {},
	}
}

func (r *rig) status(state core.State) {
	r.be.SetStatus(pane, &backend.StatusRecord{State: string(state), App: "claude-code", UpdatedAt: r.clock.Now(), OwnerPID: 100})
}

func (r *rig) enqueue(text string) core.Entry {
	e, err := r.queue.Add(ctx, pane, core.Entry{Text: text, QueuedAt: r.clock.Now()})
	if err != nil {
		r.t.Fatal(err)
	}
	return e
}

func (r *rig) send(label string) {
	if _, err := r.mail.Send(ctx, pane, store.Message{From: store.Sender{Pane: orch, Label: label}, SentAt: r.clock.Now()}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) step() *core.Typing {
	r.t.Helper()
	r.be.calls = 0
	o, err := r.d.Advance(ctx, pane)
	if err != nil {
		r.t.Fatal(err)
	}
	return o.Typed
}

func (r *rig) wantSent(want ...string) {
	r.t.Helper()
	var got []string
	for _, s := range r.be.SentText() {
		got = append(got, s.Text)
	}
	if len(got) != len(want) {
		r.t.Fatalf("typed %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			r.t.Fatalf("typed %q, want %q", got, want)
		}
	}
}

// wantFinished checks how entry id left the queue.
func (r *rig) wantFinished(id string, how store.Outcome) {
	r.t.Helper()
	_, _, fin, err := r.queue.Find(ctx, id)
	if err != nil || fin == nil || fin.Outcome != how || fin.TypedAt.IsZero() {
		r.t.Fatalf("%s finished as %+v, %v; want %s after typing", id, fin, err, how)
	}
}

func (r *rig) entryState(id string) core.EntryState {
	es, _ := r.queue.List(ctx, pane)
	for _, e := range es {
		if e.ID == id {
			return e.State
		}
	}
	return ""
}

const wakeOne = "You have 1 unread message from orch. Read it with: rex-agents read-agent-messages --unread"

func TestQueueHeadThenWakeAtNextRest(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("go ahead")
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	if r.step() == nil {
		t.Fatal("head not typed")
	}
	r.wantSent("go ahead")

	r.clock.Advance(100 * time.Millisecond)
	r.status(coretest.Working)
	r.step() // the gate sees the entry taken
	r.wantFinished("q1", store.Taken)
	r.clock.Advance(time.Second)
	r.status(coretest.Done)
	r.clock.Advance(time.Second)
	r.step()
	r.wantSent("go ahead", wakeOne)
}

func TestFlickerToIdleBetweenToolCallsTypesNothing(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("x")
	r.clock.Advance(500 * time.Millisecond)
	r.step()
	r.status(coretest.Working)
	r.step()
	r.clock.Advance(200 * time.Millisecond)
	r.status(coretest.Idle) // back to idle for 0.5 s of the 1 s rest
	r.step()
	r.clock.Advance(500 * time.Millisecond)
	r.step()
	r.wantSent()
	r.clock.Advance(500 * time.Millisecond)
	r.step()
	r.wantSent("x")
}

func TestBurstOfMailGivesOneWake(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	for i := 0; i < 5; i++ {
		r.send("orch")
		r.clock.Advance(500 * time.Millisecond)
	}
	r.clock.Advance(6 * time.Second)
	r.step()
	if got := r.be.SentText(); len(got) != 1 || got[0].Text != "You have 5 unread messages from orch. Read them with: rex-agents read-agent-messages --unread" {
		t.Fatalf("typed %+v, want one wake for all five", got)
	}
	// The agent works a turn and rests again, past the wake gap, without
	// reading the mail: the same messages are not announced twice.
	r.status(coretest.Working)
	r.step()
	r.clock.Advance(40 * time.Second)
	r.status(coretest.Done)
	r.clock.Advance(2 * time.Second)
	r.step()
	if len(r.be.SentText()) != 1 {
		t.Fatalf("typed %d lines, want the one wake", len(r.be.SentText()))
	}
}

func TestMailReadAfterTheWakeIsDecidedGivesNoWake(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	r.be.onCall = 2 // the re-read that guards the typing
	r.be.hook = func() {
		if err := r.mail.MarkRead(ctx, pane, []uint64{1}, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	r.step()
	r.wantSent()
}

func TestBlockedArrivingBetweenDecisionAndTypingIsNotTyped(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("go ahead")
	r.clock.Advance(2 * time.Second)
	r.be.onCall = 2
	r.be.hook = func() { r.status(coretest.Blocked) }
	r.step()
	r.wantSent()
	if got := r.entryState("q1"); got != core.EntryWaiting {
		t.Fatalf("entry state %q, want waiting", got)
	}
}

func TestRecordWhoseOwnerIsGoneIsNotTypedInto(t *testing.T) {
	r := newRig(t)
	r.be.SetStatus(pane, &backend.StatusRecord{State: "idle", UpdatedAt: r.clock.Now(), OwnerPID: 999})
	r.enqueue("x")
	r.clock.Advance(time.Minute)
	r.step()
	r.wantSent()
}

func TestDraftHolds(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.d.Hints = func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
		return deliver.Hints{Draft: true}, nil
	}
	r.enqueue("x")
	r.clock.Advance(time.Minute)
	r.step()
	r.wantSent()
}

func TestStalledEntryHoldsQueueAndClearsOnWorking(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("first")
	r.enqueue("second")
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	r.step()
	r.clock.Advance(6 * time.Second) // the pane never reacted
	r.step()
	if got := r.entryState("q1"); got != core.EntryStalled {
		t.Fatalf("q1 is %q, want stalled", got)
	}
	r.clock.Advance(time.Minute)
	r.step()
	r.wantSent("first") // second and the wake stay held

	r.status(coretest.Working)
	r.step()
	if r.entryState("q1") != "" {
		t.Fatal("stalled entry should be removed once the pane works")
	}
	r.wantFinished("q1", store.Taken)
	r.clock.Advance(time.Second)
	r.status(coretest.Idle)
	r.clock.Advance(2 * time.Second)
	r.step()
	r.wantSent("first", "second")
}

func TestQueueRmOfStalledReleasesTheNextWithoutAFreshRecord(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("first")
	r.enqueue("second")
	r.clock.Advance(2 * time.Second)
	r.step()
	r.clock.Advance(6 * time.Second)
	r.step()
	if got := r.entryState("q1"); got != core.EntryStalled {
		t.Fatalf("q1 is %q, want stalled", got)
	}
	if err := r.d.RemoveEntry(ctx, "q1"); err != nil {
		t.Fatal(err)
	}
	r.wantFinished("q1", store.Removed)
	r.clock.Advance(time.Second)
	r.step()
	r.wantSent("first", "second")
}

func TestRemovingAWaitingEntryReleasesNothingExtra(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("first")
	r.enqueue("second")
	r.clock.Advance(2 * time.Second)
	r.step()
	r.status(coretest.Working)
	r.step()
	if err := r.d.RemoveEntry(ctx, "q2"); err != nil {
		t.Fatal(err)
	}
	if m, _ := r.marks.Get(ctx, pane); !m.ReleasedAt.IsZero() {
		t.Fatalf("a waiting entry's removal released the queue: %+v", m)
	}
}

func TestWatcherRestartMidDeliveryNeverRetypes(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("once")
	r.clock.Advance(2 * time.Second)
	r.step()
	if err := r.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.entryState("q1"); got != core.EntryStalled {
		t.Fatalf("q1 is %q, want stalled", got)
	}
	r.clock.Advance(time.Minute)
	r.step()
	r.wantSent("once")
}

func TestGenericPaneWokenOnIdleAndTakenOnFreshRecord(t *testing.T) {
	r := newRig(t)
	r.d.Hints = func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
		return deliver.Hints{Generic: true}, nil
	}
	r.status(coretest.Idle)
	r.enqueue("hello")
	r.clock.Advance(2 * time.Second)
	r.step()
	r.wantSent("hello")
	r.clock.Advance(time.Second)
	r.status(coretest.Idle) // the program reports again, same state
	r.step()
	if r.entryState("q1") != "" {
		t.Fatal("a fresh record should count as taken")
	}
}

func TestClosedPaneDropsQueueAndMarksAndMakesMailUndeliverable(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	r.step() // a wake sets marks
	if m, _ := r.marks.Get(ctx, pane); m == (core.Marks{}) {
		t.Fatal("setup: the wake should have set marks")
	}
	r.enqueue("x")
	if err := r.d.PaneClosed(ctx, pane); err != nil {
		t.Fatal(err)
	}
	if es, _ := r.queue.List(ctx, pane); len(es) != 0 {
		t.Fatalf("queue not dropped: %+v", es)
	}
	if m, _ := r.marks.Get(ctx, pane); m != (core.Marks{}) {
		t.Fatalf("marks not dropped: %+v", m)
	}
	if _, err := r.mail.Send(ctx, pane, store.Message{}); !errors.Is(err, store.ErrUndeliverable) {
		t.Fatalf("err = %v, want undeliverable", err)
	}
}

func TestEveryTypingReadARestState(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("a")
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	r.step()
	if len(r.audit) != 1 || r.audit[0].State != coretest.Idle || r.audit[0].EntryID != "q1" {
		t.Fatalf("audit %+v", r.audit)
	}
}

// failingQueue fails Update on demand.
type failingQueue struct {
	*memory.Queue
	failUpdate bool
}

func (q *failingQueue) Update(c context.Context, e core.Entry) error {
	if q.failUpdate {
		return errors.New("disk full")
	}
	return q.Queue.Update(c, e)
}

func (q *failingQueue) Claim(c context.Context, e core.Entry) error {
	if q.failUpdate {
		return errors.New("disk full")
	}
	return q.Queue.Claim(c, e)
}

// restart is a new watcher process over the same stores.
func (r *rig) restart() {
	r.d = r.deliverer(r.d.Rules)
	if err := r.d.Recover(ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) stepDying() {
	r.be.diesAfterSend = true
	defer func() {
		r.be.diesAfterSend = false
		if v := recover(); v != nil {
			if _, ok := v.(crash); !ok {
				panic(v)
			}
		}
	}()
	r.step()
}

func TestEntryIsNotRetypedAfterTheWatcherDiesRightAfterTyping(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("once")
	r.clock.Advance(2 * time.Second)
	r.stepDying()
	r.wantSent("once")
	r.restart()
	// The pane moves on and rests again, so only the entry's own state can
	// keep it from being typed a second time.
	r.clock.Advance(time.Second)
	r.status(coretest.Working)
	r.step()
	r.clock.Advance(time.Minute)
	r.status(coretest.Idle)
	r.clock.Advance(2 * time.Second)
	r.step()
	r.wantSent("once")
}

func TestWakeIsNotRetypedAfterTheWatcherDiesRightAfterTyping(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	r.stepDying()
	r.wantSent(wakeOne)
	r.restart()
	r.clock.Advance(time.Minute)
	r.status(coretest.Working)
	r.step()
	r.clock.Advance(time.Minute)
	r.status(coretest.Idle)
	r.clock.Advance(2 * time.Second)
	r.step()
	r.wantSent(wakeOne)
}

func TestFailedRecordBeforeTypingTypesNothing(t *testing.T) {
	r := newRig(t)
	fq := &failingQueue{Queue: r.queue, failUpdate: true}
	r.d.Queue = fq
	r.status(coretest.Idle)
	r.enqueue("x")
	r.clock.Advance(2 * time.Second)
	r.be.calls = 0
	if _, err := r.d.Advance(ctx, pane); err == nil {
		t.Fatal("want the Update error")
	}
	r.wantSent()
	fq.failUpdate = false
	if r.entryState("q1") != core.EntryWaiting {
		t.Fatalf("entry is %q, want waiting", r.entryState("q1"))
	}
	r.step()
	r.wantSent("x")
}

func TestFailedSendStallsTheEntryAndRestoresMarks(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("x")
	r.clock.Advance(2 * time.Second)
	r.be.sendErr = errors.New("pane gone")
	r.be.calls = 0
	if _, err := r.d.Advance(ctx, pane); err == nil {
		t.Fatal("want the send error")
	}
	if got := r.entryState("q1"); got != core.EntryStalled {
		t.Fatalf("entry is %q, want stalled", got)
	}
	if m, _ := r.marks.Get(ctx, pane); m != (core.Marks{}) {
		t.Fatalf("marks not restored: %+v", m)
	}
}

// failWake has the first wake's send fail, the text reaching the pane or not.
func (r *rig) failWake(reached bool) {
	r.t.Helper()
	r.status(coretest.Idle)
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	if reached {
		r.be.sendErr = errors.New("rex send: timed out")
	} else {
		r.be.sendLost = errors.New("rex send: no such pane")
	}
	r.be.calls = 0
	if _, err := r.d.Advance(ctx, pane); err == nil {
		r.t.Fatal("want the send error")
	}
	r.be.sendErr, r.be.sendLost = nil, nil
}

func TestAFailedWakeSendIsNotRetypedWithinTheWakeGap(t *testing.T) {
	r := newRig(t)
	r.failWake(true)
	r.clock.Advance(20 * time.Second)
	r.step()
	r.wantSent(wakeOne)
}

func TestAFailedWakeSendThatNeverReachedThePaneIsRetriedAfterTheWakeGap(t *testing.T) {
	r := newRig(t)
	r.failWake(false)
	r.step()
	r.wantSent()
	r.clock.Advance(30 * time.Second)
	r.step()
	r.wantSent(wakeOne)
}

func TestAFailedWakeSendLeavesThePaneTypable(t *testing.T) {
	r := newRig(t)
	r.failWake(false)
	r.enqueue("x")
	r.step()
	r.wantSent("x")
}

func TestAdvanceAdvisesTheCaller(t *testing.T) {
	// Held: a draft with something waiting behind it, and no time to wait for.
	r := newRig(t)
	r.status(coretest.Idle)
	r.d.Hints = func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
		return deliver.Hints{Draft: true}, nil
	}
	r.enqueue("x")
	r.clock.Advance(time.Minute)
	if o, err := r.d.Advance(ctx, pane); err != nil || !o.Held || o.Typed != nil || o.Acted || !o.Recheck.IsZero() {
		t.Fatalf("%+v %v", o, err)
	}

	// A pane that has not rested long enough: look again when it will have.
	r = newRig(t)
	r.status(coretest.Idle)
	r.enqueue("y")
	o, err := r.d.Advance(ctx, pane)
	if err != nil || o.Typed != nil || o.Held || !o.Recheck.Equal(r.clock.Now().Add(time.Second)) {
		t.Fatalf("%+v %v", o, err)
	}

	// Typing is an action: decide again at once.
	r.clock.Advance(time.Second)
	if o, err := r.d.Advance(ctx, pane); err != nil || o.Typed == nil || !o.Acted {
		t.Fatalf("%+v %v", o, err)
	}
}

// A second typer holding a view from before the first one typed must lose in
// the store, not type the same text again.
func (r *rig) rival() *deliver.Deliverer {
	return r.deliverer(r.d.Rules)
}

func TestSecondTyperLosesTheEntryClaim(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.enqueue("once")
	r.clock.Advance(time.Minute)
	rival := r.rival()
	calls := 0
	r.d.Hints = func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
		calls++
		if calls == 2 { // the fresh read before typing: the rival types in the gap after it
			if _, err := rival.Advance(ctx, pane); err != nil {
				t.Error(err)
			}
		}
		return deliver.Hints{}, nil
	}
	r.step()
	r.wantSent("once")
}

func TestSecondTyperLosesTheWakeMarks(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.send("orch")
	r.clock.Advance(time.Minute)
	rival := r.rival()
	calls := 0
	r.d.Hints = func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
		calls++
		if calls == 2 {
			if _, err := rival.Advance(ctx, pane); err != nil {
				t.Error(err)
			}
		}
		return deliver.Hints{}, nil
	}
	r.step()
	if got := r.be.SentText(); len(got) != 1 {
		t.Fatalf("one wake, got %d: %+v", len(got), got)
	}
}

func TestAnAnnouncementByTheHookCancelsAWakeAboutToBeTyped(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	r.send("orch")
	r.clock.Advance(time.Minute)
	calls := 0
	r.d.Hints = func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
		calls++
		if calls == 2 { // the hook announces the mail between the re-read and the typing
			_ = r.marks.Update(ctx, pane, func(m core.Marks) (core.Marks, error) { m.NoticeMark = 1; return m, nil })
		}
		return deliver.Hints{}, nil
	}
	r.step()
	r.wantSent()
}

// slowForeground holds one pane's Foreground call, as a slow Rex would.
type slowForeground struct {
	*hookBackend
	slow    backend.PaneRef
	entered chan struct{}
	release chan struct{}
}

func (s *slowForeground) Foreground(c context.Context, p backend.PaneRef) (int, string, error) {
	if p == s.slow {
		close(s.entered)
		<-s.release
	}
	return s.hookBackend.Foreground(c, p)
}

func TestOnePanesSlowForegroundDoesNotHoldUpAnother(t *testing.T) {
	r := newRig(t)
	other := backend.PaneRef{Host: "local", Session: "s", Pane: "p2"}
	r.be.AddPane(other, "other", 100)
	r.be.SetStatus(other, &backend.StatusRecord{State: "idle", App: "claude-code", UpdatedAt: r.clock.Now(), OwnerPID: 100})
	r.status(coretest.Idle)
	slow := &slowForeground{hookBackend: r.be, slow: pane, entered: make(chan struct{}), release: make(chan struct{})}
	r.d.Backend = slow

	done := make(chan struct{})
	go func() { defer close(done); _, _ = r.d.Advance(ctx, pane) }()
	<-slow.entered
	finished := make(chan struct{})
	go func() { defer close(finished); _, _ = r.d.Advance(ctx, other) }()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("another pane's step waited behind a slow Foreground call")
	}
	close(slow.release)
	<-done
}

// A harness that ends its turn while a background shell runs keeps reporting
// working to Rex; its turn hook is what says it is at rest.
func (r *rig) turnEnded(at time.Time) {
	r.t.Helper()
	err := r.marks.Update(ctx, pane, func(m core.Marks) (core.Marks, error) { m.TurnEndedAt = at; return m, nil })
	if err != nil {
		r.t.Fatal(err)
	}
}

func TestTurnEndedWhileRexSaysWorkingTypesQueueAndWake(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Working)
	r.enqueue("go ahead")
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	r.step()
	r.wantSent() // mid-turn: nothing typed

	r.turnEnded(r.clock.Now())
	r.clock.Advance(time.Second)
	if r.step() == nil {
		t.Fatal("queue head not typed at turn end")
	}
	r.wantSent("go ahead")
}

func TestTurnEndedWakeIsTyped(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Working)
	r.send("orch")
	r.clock.Advance(6 * time.Second)
	r.turnEnded(r.clock.Now())
	r.clock.Advance(time.Second)
	r.step()
	r.wantSent(wakeOne)
}

func TestNextTurnStartClearsTurnEnd(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Working)
	r.enqueue("x")
	r.clock.Advance(6 * time.Second)
	r.turnEnded(r.clock.Now())
	err := r.marks.Update(ctx, pane, func(m core.Marks) (core.Marks, error) {
		m.TurnStartedAt = r.clock.Now().Add(time.Millisecond)
		return m, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(2 * time.Second)
	r.step()
	r.wantSent()
}

func TestTurnEndedNeverTypesIntoBlockedOrError(t *testing.T) {
	for _, st := range []core.State{coretest.Blocked, coretest.Error} {
		r := newRig(t)
		r.status(st)
		r.enqueue("x")
		r.send("orch")
		r.clock.Advance(6 * time.Second)
		r.turnEnded(r.clock.Now())
		r.clock.Advance(2 * time.Second)
		r.step()
		r.wantSent()
	}
}

func TestSendersAreNamedOnlyWhenAWakeIsTyped(t *testing.T) {
	r := newRig(t)
	far := backend.PaneRef{Host: "work", Pane: "block:far"}
	if _, err := r.mail.Send(ctx, pane, store.Message{From: store.Sender{Pane: far, Label: "orch", HostID: "h-gone"}, SentAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	r.status(coretest.Working)
	for range 10 {
		r.clock.Advance(6 * time.Second)
		r.step()
	}
	if r.m.named != 0 {
		t.Fatalf("%d name lookups while the pane was busy", r.m.named)
	}
	r.status(coretest.Idle)
	r.clock.Advance(6 * time.Second)
	r.step()
	if got := r.be.SentText(); len(got) != 1 || r.m.named != 1 {
		t.Fatalf("typed %+v after %d lookups; want one wake and one lookup", got, r.m.named)
	}
}

func TestAWakeShowsASenderOnAnotherMachineByItsNameHereNow(t *testing.T) {
	r := newRig(t)
	r.m.shown = map[string]string{"h-b": "studio"}
	far := backend.PaneRef{Host: "work", Pane: "block:far"}
	if _, err := r.mail.Send(ctx, pane, store.Message{From: store.Sender{Pane: far, Label: "orch", HostID: "h-b"}, SentAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	r.status(coretest.Idle)
	r.clock.Advance(6 * time.Second)
	r.step()
	if got := r.be.SentText(); len(got) != 1 || got[0].Text != "You have 1 unread message from orch@studio. Read it with: rex-agents read-agent-messages --unread" {
		t.Fatalf("typed %+v", got)
	}
}
