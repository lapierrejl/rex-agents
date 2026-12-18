package app

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// onKey runs then a second after each key, as an agent that takes the key
// changes its record or its marks a moment later.
type onKey struct {
	*fake.Fake
	r    *waitRig
	then func(at time.Time)
}

func (k *onKey) SendKey(ctx context.Context, ref backend.PaneRef, keys ...string) error {
	if err := k.Fake.SendKey(ctx, ref, keys...); err != nil {
		return err
	}
	k.r.clock.AfterFunc(time.Second, func() { k.then(k.r.clock.Now()) })
	return nil
}

// stopsBetween reports a working pane on the first status read and an idle
// one on every read after it.
type stopsBetween struct {
	*fake.Fake
	reads int
}

func (s *stopsBetween) Status(ctx context.Context, ref backend.PaneRef) (*backend.StatusRecord, error) {
	s.reads++
	rec, err := s.Fake.Status(ctx, ref)
	if s.reads > 1 && rec != nil {
		idle := *rec
		idle.State = "idle"
		return &idle, err
	}
	return rec, err
}

type interruptRig struct {
	*waitRig
	in    Interrupter
	marks *memory.Marks
}

func newInterruptRig(t *testing.T, cfg config.Config, be backend.Backend) *interruptRig {
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w := newWaitRig(t)
	if be == nil {
		be = w.be
	}
	w.w.Backend, w.w.Adapters = be, reg
	r := &interruptRig{waitRig: w, marks: memory.NewMarks()}
	q := Queuer{Rules: cfg.Rules(), Backend: be, Queue: w.queue, Clock: w.clock, Names: func(context.Context, []string) map[string]string { return nil }}
	r.in = Interrupter{
		Backend: be, Rules: cfg.Rules(), Dialogs: unlocked(), Reader: DirectReader{be, reg}, Marks: r.marks,
		Waiter: w.w, Timeout: 5 * time.Second, Enqueue: Enqueue{Queuer: q, Wake: func(context.Context) {}},
	}
	return r
}

// restsOnKey makes the pane go idle a second after the key.
func (r *interruptRig) restsOnKey() {
	r.in.Backend = &onKey{Fake: r.be, r: r.waitRig, then: func(at time.Time) { r.state("idle", at) }}
}

func (r *interruptRig) stop() (core.State, error) {
	var st core.State
	_, err := r.run(r.w.Poll, nil, func() (err error) {
		st, err = r.in.Stop(context.Background(), pane)
		return err
	})
	return st, err
}

func (r *interruptRig) stopThenQueue(prompt string) (Queued, error) {
	var q Queued
	_, err := r.run(r.w.Poll, nil, func() (err error) {
		q, err = r.in.StopThenQueue(context.Background(), pane, Caller{}, prompt)
		return err
	})
	return q, err
}

func (r *interruptRig) queued() []core.Entry {
	entries, err := r.queue.List(context.Background(), pane)
	if err != nil {
		r.t.Fatal(err)
	}
	return entries
}

func (r *interruptRig) turnEnded(at time.Time) {
	err := r.marks.Update(context.Background(), pane, func(m core.Marks) (core.Marks, error) {
		m.TurnStartedAt, m.TurnEndedAt = at.Add(-time.Minute), at
		return m, nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

// withClearKeys is the defaults with claude's clear-input keys set to keys.
func withClearKeys(keys ...string) config.Config {
	cfg := config.Defaults()
	claude := cfg.Agents["claude"]
	claude.ClearInputKeys = keys
	cfg.Agents["claude"] = claude
	return cfg
}

// typedBox shows text left in Claude's input box.
func (r *interruptRig) typedBox() {
	r.be.SetScreen(pane, screenFixture(r.t, "../backend/rex/testdata/claude_typed.vt"))
}

func keysOf(ks []fake.Key) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = k.Key
	}
	return out
}

func idsOf(es []core.Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.ID
	}
	return out
}

// headAtKey records the queue's head as each key is sent.
type headAtKey struct {
	backend.Backend
	r     *interruptRig
	heads []string
}

func (h *headAtKey) SendKey(ctx context.Context, ref backend.PaneRef, keys ...string) error {
	head := ""
	if q := h.r.queued(); len(q) > 0 {
		head = q[0].ID
	}
	h.heads = append(h.heads, head)
	return h.Backend.SendKey(ctx, ref, keys...)
}

func TestStopThenQueuePutsThePromptFirstThenClearsTheBox(t *testing.T) {
	r := newInterruptRig(t, withClearKeys("ctrl+a", "ctrl+k"), nil)
	r.restsOnKey()
	keys := &headAtKey{Backend: r.in.Backend, r: r}
	r.in.Backend = keys
	start := r.clock.Now()
	r.state("working", start)
	r.typedBox()
	older := []string{r.add(), r.add()}
	q, err := r.stopThenQueue("do this instead")
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(r.be.SentKeys()); !reflect.DeepEqual(got, []string{"escape", "ctrl+a", "ctrl+k"}) {
		t.Fatalf("pressed %v", got)
	}
	if keys.heads[1] != q.Entry.ID {
		t.Fatalf("head when the box was cleared: %q, want the new entry %q", keys.heads[1], q.Entry.ID)
	}
	if got, want := idsOf(r.queued()), append([]string{q.Entry.ID}, older...); !reflect.DeepEqual(got, want) {
		t.Fatalf("queue %v, want %v", got, want)
	}
	if !reflect.DeepEqual(idsOf(q.Behind), older) || q.Box != BoxCleared || q.State != "idle" || q.Entry.Text != "do this instead" {
		t.Fatalf("returned %+v", q)
	}
	if rested := start.Add(time.Second); q.Entry.QueuedAt.Before(rested) {
		t.Fatalf("queued at %v, before the agent rested at %v", q.Entry.QueuedAt, rested)
	}
}

func TestStopThenQueueWithAnEmptyBoxPressesNoClearKey(t *testing.T) {
	r := newInterruptRig(t, withClearKeys("ctrl+a"), nil)
	r.restsOnKey()
	r.state("working", r.clock.Now())
	r.be.SetScreen(pane, screenFixture(t, "../backend/rex/testdata/claude_ready.vt"))
	q, err := r.stopThenQueue("do this instead")
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(r.be.SentKeys()); !reflect.DeepEqual(got, []string{"escape"}) || q.Box != BoxEmpty {
		t.Fatalf("pressed %v, box %s", got, q.Box)
	}
}

func TestStopThenQueueWithNoClearKeysLeavesTheTextAndSaysSo(t *testing.T) {
	r := newInterruptRig(t, withClearKeys(), nil)
	r.restsOnKey()
	r.state("working", r.clock.Now())
	r.typedBox()
	q, err := r.stopThenQueue("do this instead")
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(r.be.SentKeys()); !reflect.DeepEqual(got, []string{"escape"}) || q.Box != BoxKept || q.Harness != "claude" {
		t.Fatalf("pressed %v, returned %+v", got, q)
	}
}

func TestStopLeavesTheBoxAsItIs(t *testing.T) {
	r := newInterruptRig(t, withClearKeys("ctrl+a"), nil)
	r.restsOnKey()
	r.state("working", r.clock.Now())
	r.typedBox()
	if _, err := r.stop(); err != nil {
		t.Fatal(err)
	}
	if got := keysOf(r.be.SentKeys()); !reflect.DeepEqual(got, []string{"escape"}) {
		t.Fatalf("pressed %v", got)
	}
}

func TestStopThatNeverRestsTimesOutAndQueuesNothing(t *testing.T) {
	r := newInterruptRig(t, config.Defaults(), nil)
	r.state("working", r.clock.Now())
	_, err := r.stopThenQueue("do this instead")
	var to *WaitTimeout
	if !errors.As(err, &to) {
		t.Fatalf("err %v, want a timeout", err)
	}
	if len(r.be.SentKeys()) != 1 || len(r.queued()) != 0 {
		t.Fatalf("pressed %v, queued %v", r.be.SentKeys(), r.queued())
	}
}

func TestATurnEndedByItsHookCountsAsAtRest(t *testing.T) {
	r := newInterruptRig(t, config.Defaults(), nil)
	r.in.Backend = &onKey{Fake: r.be, r: r.waitRig, then: r.turnEnded}
	r.state("working", r.clock.Now())
	st, err := r.stop()
	if err != nil || st != "done" {
		t.Fatalf("state %s, err %v", st, err)
	}
}

func TestStopThenQueueRefusesAnEmptyPromptBeforePressing(t *testing.T) {
	r := newInterruptRig(t, config.Defaults(), nil)
	r.state("working", r.clock.Now())
	_, err := r.stopThenQueue("")
	if !errors.Is(err, core.ErrEmptyEntry) || len(r.be.SentKeys()) != 0 {
		t.Fatalf("err %v, pressed %v", err, r.be.SentKeys())
	}
}

func TestStopPressesNothingAndSaysWhyWhenAGateFails(t *testing.T) {
	noKey := config.Defaults()
	claude := noKey.Agents["claude"]
	claude.InterruptKey = ""
	noKey.Agents["claude"] = claude
	for _, tc := range []struct {
		name  string
		cfg   config.Config
		state string
		app   string
		marks func(r *interruptRig)
		swap  func(*fake.Fake) backend.Backend
		want  RefusalKind
	}{
		{"idle", config.Defaults(), "idle", "claude-code", nil, nil, NotWorking},
		{"blocked", config.Defaults(), "blocked", "claude-code", nil, nil, NotWorking},
		{"working, but its turn hook says the turn ended", config.Defaults(), "working", "claude-code",
			func(r *interruptRig) { r.turnEnded(r.clock.Now()) }, nil, NotWorking},
		{"no adapter", config.Defaults(), "working", "not-an-agent", nil, nil, NoAdapter},
		{"no interrupt key", noKey, "working", "claude-code", nil, nil, NoInterruptKey},
		{"stopped before the key", config.Defaults(), "working", "claude-code", nil,
			func(f *fake.Fake) backend.Backend { return &stopsBetween{Fake: f} }, StoppedWorking},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fake.New()
			f.AddPane(pane, "worker", 7)
			var be backend.Backend = f
			if tc.swap != nil {
				be = tc.swap(f)
			}
			r := newInterruptRig(t, tc.cfg, be)
			f.SetStatus(pane, &backend.StatusRecord{App: tc.app, State: tc.state, OwnerPID: 7})
			if tc.marks != nil {
				tc.marks(r)
			}
			_, err := r.stop()
			var refusal *Refusal
			if !errors.As(err, &refusal) || refusal.Kind != tc.want {
				t.Fatalf("err %v, want refusal %d", err, tc.want)
			}
			if keys := f.SentKeys(); len(keys) != 0 {
				t.Fatalf("pressed %v", keys)
			}
		})
	}
}

func TestASecondStopDuringTheFirstsWaitPressesNothing(t *testing.T) {
	r := newInterruptRig(t, config.Defaults(), nil)
	r.restsOnKey()
	var mu sync.Mutex
	r.in.Dialogs = &Dialogs{Lock: func(context.Context, string) (func(), error) { mu.Lock(); return mu.Unlock, nil }}
	r.state("working", r.clock.Now())
	second := make(chan error, 1)
	_, err := r.run(r.w.Poll, nil, func() error {
		go func() {
			for len(r.be.SentKeys()) == 0 {
				time.Sleep(time.Millisecond)
			}
			_, err := r.in.Stop(context.Background(), pane)
			second <- err
		}()
		_, err := r.in.Stop(context.Background(), pane)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var refusal *Refusal
	if err := <-second; !errors.As(err, &refusal) || refusal.Kind != NotWorking {
		t.Fatalf("second stop: %v, want not working", err)
	}
	if keys := r.be.SentKeys(); len(keys) != 1 {
		t.Fatalf("pressed %v, want one key", keys)
	}
}

func TestStopPressesNothingInAPaneThatIsGone(t *testing.T) {
	r := newInterruptRig(t, config.Defaults(), nil)
	gone := backend.PaneRef{Session: pane.Session, Pane: "not-there"}
	_, err := r.in.Stop(context.Background(), gone)
	if !errors.Is(err, backend.ErrNoPane) || len(r.be.SentKeys()) != 0 {
		t.Fatalf("err %v, pressed %v", err, r.be.SentKeys())
	}
}

func TestStopThenQueueWithAFullQueuePressesNothing(t *testing.T) {
	r := newInterruptRig(t, config.Defaults(), nil)
	r.state("working", r.clock.Now())
	for range r.in.Rules.QueueEntries {
		r.add()
	}
	_, err := r.stopThenQueue("do this instead")
	if !errors.Is(err, core.ErrQueueFull) || len(r.be.SentKeys()) != 0 {
		t.Fatalf("err %v, pressed %v", err, r.be.SentKeys())
	}
}

// failsAfter fails every SendKey after the first n.
type failsAfter struct {
	backend.Backend
	n int
}

func (f *failsAfter) SendKey(ctx context.Context, ref backend.PaneRef, keys ...string) error {
	if f.n == 0 {
		return errors.New("send-key failed")
	}
	f.n--
	return f.Backend.SendKey(ctx, ref, keys...)
}

func TestAClearThatFailsStillGivesTheQueuedEntry(t *testing.T) {
	r := newInterruptRig(t, withClearKeys("ctrl+a"), nil)
	r.restsOnKey()
	r.in.Backend = &failsAfter{Backend: r.in.Backend, n: 1}
	r.state("working", r.clock.Now())
	r.typedBox()
	q, err := r.stopThenQueue("do this instead")
	var notCleared *NotCleared
	if !errors.As(err, &notCleared) {
		t.Fatalf("err %v, want NotCleared", err)
	}
	if head := r.queued(); len(head) != 1 || notCleared.Entry.ID != head[0].ID || q.Entry.ID != head[0].ID || q.Box != BoxNotCleared {
		t.Fatalf("queued %+v, error's entry %+v, returned %+v", head, notCleared.Entry, q)
	}
}
