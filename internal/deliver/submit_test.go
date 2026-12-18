package deliver_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/coretest"
	"github.com/lapierrejl/rex-agents/internal/deliver"
)

const submitDelay = 500 * time.Millisecond

type stepResult struct {
	typed *core.Typing
	err   error
}

// submitRig is a rig whose Advance presses Enter after submitDelay.
type submitRig struct {
	*rig
	screenBlocked atomic.Bool
}

func newSubmitRig(t *testing.T) *submitRig {
	s := &submitRig{rig: newRig(t)}
	s.d.Submit = deliver.Submit{
		Delay:         func(context.Context, backend.PaneRef) (time.Duration, error) { return submitDelay, nil },
		ScreenBlocked: func(context.Context, backend.PaneRef) (bool, error) { return s.screenBlocked.Load(), nil },
	}
	return s
}

// stepAsync runs Advance, which blocks for the submit delay, and returns once it
// is waiting on the fake clock.
func (s *submitRig) stepAsync(c context.Context) <-chan stepResult {
	out := make(chan stepResult, 1)
	go func() {
		o, err := s.d.Advance(c, pane)
		out <- stepResult{o.Typed, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for s.clock.Pending() == 0 {
		select {
		case r := <-out:
			s.t.Fatalf("Advance returned without waiting: %+v", r)
		default:
		}
		if time.Now().After(deadline) {
			s.t.Fatal("Advance never waited on the clock")
		}
		runtime.Gosched()
	}
	return out
}

func (s *submitRig) finish(out <-chan stepResult) stepResult {
	s.t.Helper()
	select {
	case r := <-out:
		return r
	case <-time.After(5 * time.Second):
		s.t.Fatal("Advance did not return")
		return stepResult{}
	}
}

func (s *submitRig) keys() int { return len(s.be.SentKeys()) }

func (s *submitRig) lastAudit() deliver.Typed { return s.audit[len(s.audit)-1] }

func TestEnterIsPressedOnlyAfterTheSubmitDelay(t *testing.T) {
	s := newSubmitRig(t)
	s.status(coretest.Idle)
	e := s.enqueue("go ahead")
	s.clock.Advance(time.Second)

	out := s.stepAsync(ctx)
	s.wantSent("go ahead")
	s.clock.Advance(submitDelay - time.Millisecond)
	if s.keys() != 0 {
		t.Fatal("Enter pressed before the delay")
	}
	s.clock.Advance(time.Millisecond)
	if r := s.finish(out); r.err != nil || r.typed == nil {
		t.Fatalf("%+v", r)
	}
	keys := s.be.SentKeys()
	if len(keys) != 1 || keys[0].Key != backend.KeyEnter || keys[0].Pane != pane {
		t.Fatalf("keys %+v", keys)
	}
	if s.entryState(e.ID) != core.EntryDelivering || !s.lastAudit().Submitted {
		t.Fatalf("entry %s audit %+v", s.entryState(e.ID), s.lastAudit())
	}
}

func TestNoEnterWhenThePaneBlocksDuringTheDelay(t *testing.T) {
	s := newSubmitRig(t)
	s.status(coretest.Idle)
	e := s.enqueue("go ahead")
	s.clock.Advance(time.Second)

	out := s.stepAsync(ctx)
	s.status(coretest.Blocked)
	s.clock.Advance(submitDelay)
	if r := s.finish(out); r.err != nil {
		t.Fatal(r.err)
	}
	if s.keys() != 0 {
		t.Fatalf("Enter pressed on a blocked pane: %+v", s.be.SentKeys())
	}
	if got := s.entryState(e.ID); got != core.EntryStalled {
		t.Fatalf("entry is %s, want stalled", got)
	}
	if s.lastAudit().Submitted {
		t.Fatal("audit says submitted")
	}

	// A stalled entry is never typed again, even once the pane rests.
	s.status(coretest.Idle)
	s.clock.Advance(time.Minute)
	s.step()
	s.wantSent("go ahead")
	if s.keys() != 0 {
		t.Fatal("Enter pressed on retype")
	}
}

func TestNoEnterOnATrustOrLoginScreen(t *testing.T) {
	s := newSubmitRig(t)
	s.status(coretest.Idle)
	e := s.enqueue("go ahead")
	s.clock.Advance(time.Second)

	out := s.stepAsync(ctx)
	s.screenBlocked.Store(true) // a dialog the status record does not show
	s.clock.Advance(submitDelay)
	s.finish(out)
	if s.keys() != 0 || s.entryState(e.ID) != core.EntryStalled {
		t.Fatalf("keys %d entry %s", s.keys(), s.entryState(e.ID))
	}
}

func TestNoEnterWhenTheRecordWentStale(t *testing.T) {
	s := newSubmitRig(t)
	s.status(coretest.Idle)
	s.enqueue("go ahead")
	s.clock.Advance(time.Second)

	out := s.stepAsync(ctx)
	s.be.SetForeground(pane, 999, "bash") // the program that set the record is gone
	s.clock.Advance(submitDelay)
	s.finish(out)
	if s.keys() != 0 {
		t.Fatal("Enter pressed on a stale record")
	}
}

func TestWakeLineIsSubmittedToo(t *testing.T) {
	s := newSubmitRig(t)
	s.status(coretest.Idle)
	s.send("orch")
	s.clock.Advance(6 * time.Second)

	out := s.stepAsync(ctx)
	s.clock.Advance(submitDelay)
	if r := s.finish(out); r.err != nil || r.typed == nil || r.typed.Kind != core.TypeWake {
		t.Fatalf("%+v", r)
	}
	s.wantSent(wakeOne)
	if s.keys() != 1 {
		t.Fatalf("keys %d", s.keys())
	}
}

func TestWakeLineIsNotSubmittedWhenThePaneBlocksDuringTheDelay(t *testing.T) {
	s := newSubmitRig(t)
	s.status(coretest.Idle)
	s.send("orch")
	s.clock.Advance(6 * time.Second)

	out := s.stepAsync(ctx)
	s.status(coretest.Blocked)
	s.clock.Advance(submitDelay)
	s.finish(out)
	if s.keys() != 0 {
		t.Fatal("Enter pressed")
	}
	if s.lastAudit().Submitted {
		t.Fatal("audit says submitted")
	}
}

func TestCancelledWhileWaitingPressesNothingAndStallsTheEntry(t *testing.T) {
	s := newSubmitRig(t)
	s.status(coretest.Idle)
	e := s.enqueue("go ahead")
	s.clock.Advance(time.Second)

	c, cancel := context.WithCancel(ctx)
	out := s.stepAsync(c)
	cancel()
	r := s.finish(out)
	if !errors.Is(r.err, context.Canceled) {
		t.Fatalf("err %v", r.err)
	}
	if s.keys() != 0 || s.entryState(e.ID) != core.EntryStalled {
		t.Fatalf("keys %d entry %s", s.keys(), s.entryState(e.ID))
	}
}

// lateEnterPane models Codex 0.177.1: an Enter less than ignoreWithin after
// the paste is dropped; a later one starts a turn.
type lateEnterPane struct {
	*hookBackend
	s            *submitRig
	ignoreWithin time.Duration
	pasted       time.Time
}

func (l *lateEnterPane) SendText(c context.Context, p backend.PaneRef, text string) error {
	l.pasted = l.s.clock.Now()
	if err := l.hookBackend.SendText(c, p, text); err != nil {
		return err
	}
	l.be().SetScreen(p, codexPrompt(fmt.Sprintf("[Pasted Content %d chars]", len(text))))
	return nil
}

func (l *lateEnterPane) be() *fake.Fake { return l.Fake }

// codexPrompt is Codex's prompt line with a draft in it; the placeholder is
// drawn in cyan (palette 6), not faint.
func codexPrompt(draft string) backend.Screen {
	line := backend.Line{{Rune: '›'}, {Rune: ' '}}
	for _, r := range draft {
		line = append(line, backend.Cell{Rune: r, Fg: "6"})
	}
	return backend.Screen{Lines: []backend.Line{line}}
}

func (l *lateEnterPane) draft(t *testing.T) bool {
	scr, err := l.Capture(context.Background(), pane)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(scr.Text(), "[Pasted Content")
}

func (l *lateEnterPane) SendKey(c context.Context, p backend.PaneRef, keys ...string) error {
	if err := l.hookBackend.SendKey(c, p, keys...); err != nil {
		return err
	}
	if l.s.clock.Now().Sub(l.pasted) >= l.ignoreWithin {
		l.s.status(coretest.Working)
		l.be().SetScreen(p, codexPrompt(""))
	}
	return nil
}

// resolvedDelay is the submit delay the built-in config gives an agent.
func resolvedDelay(t *testing.T, name string) time.Duration {
	reg, err := agent.NewRegistry(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	a, ok := reg.ByName(name)
	if !ok {
		t.Fatalf("no adapter %s", name)
	}
	return a.SubmitDelay()
}

func newLateEnterRig(t *testing.T, delay time.Duration) (*submitRig, *lateEnterPane) {
	s := newSubmitRig(t)
	pane := &lateEnterPane{hookBackend: s.be, s: s, ignoreWithin: 1300 * time.Millisecond}
	s.d.Backend = pane
	s.d.Submit.Delay = func(context.Context, backend.PaneRef) (time.Duration, error) { return delay, nil }
	s.status(coretest.Idle)
	s.clock.Advance(time.Second)
	return s, pane
}

func TestAPaneThatDropsAnEarlyEnterTakesTheEntryAfterCodexsDelay(t *testing.T) {
	delay := resolvedDelay(t, "codex")
	s, screen := newLateEnterRig(t, delay)
	e := s.enqueue("a long paste")
	out := s.stepAsync(ctx)
	s.clock.Advance(delay)
	s.finish(out)
	s.step()
	if screen.draft(t) {
		t.Fatal("the draft is still in the prompt after the Enter was taken")
	}
	if got := s.entryState(e.ID); got != "" {
		t.Fatalf("entry is %q, want taken and removed", got)
	}
}

func TestAPaneThatDropsAnEarlyEnterStallsTheEntryAtHalfASecond(t *testing.T) {
	delay := resolvedDelay(t, "claude")
	if delay != 500*time.Millisecond {
		t.Fatalf("claude's delay is %v", delay)
	}
	s, screen := newLateEnterRig(t, delay)
	e := s.enqueue("a long paste")
	out := s.stepAsync(ctx)
	s.clock.Advance(delay)
	s.finish(out)
	s.clock.Advance(6 * time.Second)
	s.step()
	if !screen.draft(t) {
		t.Fatal("the dropped Enter should leave the draft in the prompt")
	}
	if got := s.entryState(e.ID); got != core.EntryStalled {
		t.Fatalf("entry is %q, want stalled", got)
	}
}

// Guard: whatever the pane does short of working or a new turn end, a
// submitted entry that is not taken stalls rather than being taken.
func TestAnEnterThePaneNeverActsOnLeavesTheEntryStalled(t *testing.T) {
	for name, after := range map[string]func(*submitRig){
		"record unchanged": func(*submitRig) {},
		"done then idle":   func(s *submitRig) { s.status(coretest.Idle) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSubmitRig(t)
			s.status(coretest.Done)
			e := s.enqueue("a long paste")
			s.clock.Advance(time.Second)
			out := s.stepAsync(ctx)
			s.clock.Advance(submitDelay)
			s.finish(out)
			after(s)
			s.clock.Advance(6 * time.Second)
			s.step()
			if got := s.entryState(e.ID); got != core.EntryStalled {
				t.Fatalf("entry is %q, want stalled", got)
			}
		})
	}
}
