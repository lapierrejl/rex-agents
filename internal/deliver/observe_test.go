package deliver_test

import (
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/coretest"
)

func (r *rig) observe(p backend.PaneRef, state core.State, at time.Time) {
	r.d.Observe(p, &backend.StatusRecord{State: string(state), App: "claude-code", UpdatedAt: at, OwnerPID: 100})
}

// typeIntoDone types entry x into a pane that has been done since before it.
func (r *rig) typeIntoDone() {
	r.t.Helper()
	r.status(coretest.Done)
	r.enqueue("x")
	r.clock.Advance(2 * time.Second)
	r.step()
	r.wantSent("x")
}

// gateAfterWindow steps once the stall window is over and returns the entry's
// state: "" when it was removed as taken.
func (r *rig) gateAfterWindow() core.EntryState {
	r.t.Helper()
	r.clock.Advance(6 * time.Second)
	r.step()
	r.wantSent("x")
	return r.entryState("q1")
}

// A turn that starts and ends between two Status reads, in every order the
// worker's reads and the watcher's events can be handled in.
func TestAFastTurnIsTakenWhateverTheOrderOfReadsAndEvents(t *testing.T) {
	cases := []struct {
		name string
		turn func(r *rig, working, done time.Time)
	}{
		{"events before the read", func(r *rig, working, done time.Time) {
			r.observe(pane, coretest.Working, working)
			r.observe(pane, coretest.Done, done)
			r.status(coretest.Done)
		}},
		{"read before the events", func(r *rig, working, done time.Time) {
			r.status(coretest.Done)
			r.step()
			r.observe(pane, coretest.Working, working)
			r.observe(pane, coretest.Done, done)
		}},
		{"only the working event, after the read", func(r *rig, working, done time.Time) {
			r.status(coretest.Done)
			r.step()
			r.observe(pane, coretest.Working, working)
		}},
		{"a read in flight while the working event is handled", func(r *rig, working, done time.Time) {
			r.be.onCall, r.be.hook = 1, func() { r.observe(pane, coretest.Working, working) }
			r.step()
			r.be.hook = nil
			r.status(coretest.Done)
			r.observe(pane, coretest.Done, done)
		}},
		{"events only", func(r *rig, working, done time.Time) {
			r.observe(pane, coretest.Working, working)
			r.observe(pane, coretest.Done, done)
		}},
		{"reads only", func(r *rig, working, done time.Time) {
			r.status(coretest.Working)
			r.step()
			r.clock.Advance(done.Sub(working))
			r.status(coretest.Done)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.typeIntoDone()
			r.clock.Advance(100 * time.Millisecond)
			working := r.clock.Now()
			r.clock.Advance(100 * time.Millisecond)
			c.turn(r, working, r.clock.Now())
			if got := r.gateAfterWindow(); got != "" {
				t.Fatalf("entry is %q, want removed as taken", got)
			}
		})
	}
}

// Text left unsent in the box: nothing here shows a turn after the typing.
func TestNoChangeAfterTheTypingLeavesTheEntryStalled(t *testing.T) {
	cases := []struct {
		name string
		seen func(r *rig, before time.Time)
	}{
		{"the same state written again", func(r *rig, before time.Time) {
			r.clock.Advance(time.Second)
			r.observe(pane, coretest.Done, r.clock.Now())
			r.status(coretest.Done)
		}},
		{"events from before the typing handled late", func(r *rig, before time.Time) {
			r.observe(pane, coretest.Working, before)
			r.observe(pane, coretest.Done, before.Add(time.Second))
			r.status(coretest.Done)
		}},
		{"another pane's turn and a child record's", func(r *rig, before time.Time) {
			other := backend.PaneRef{Host: "local", Session: "s", Pane: "p2"}
			r.be.AddPane(other, "other", 100)
			r.be.SetStatus(other, &backend.StatusRecord{State: string(coretest.Done), App: "claude-code", UpdatedAt: before, OwnerPID: 100})
			if _, err := r.d.Advance(ctx, other); err != nil {
				t.Fatal(err)
			}
			r.clock.Advance(time.Second)
			r.observe(other, coretest.Working, r.clock.Now())
			r.d.Observe(pane, &backend.StatusRecord{ID: "trust", State: string(coretest.Working), UpdatedAt: r.clock.Now()})
			r.clock.Advance(time.Second)
			r.observe(other, coretest.Done, r.clock.Now())
			r.d.Observe(pane, &backend.StatusRecord{ID: "trust", State: string(coretest.Done), UpdatedAt: r.clock.Now()})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			before := r.clock.Now()
			r.typeIntoDone()
			c.seen(r, before)
			if got := r.gateAfterWindow(); got != core.EntryStalled {
				t.Fatalf("entry is %q, want stalled", got)
			}
			r.clock.Advance(time.Minute)
			r.step()
			if got := r.entryState("q1"); got != core.EntryStalled {
				t.Fatalf("entry is %q after a minute, want still stalled", got)
			}
		})
	}
}

// The next entry waits a rest from the end of a turn only the events saw, and
// is typed once.
func TestTheEntryAfterAFastTurnIsTypedOnceAfterARest(t *testing.T) {
	r := newRig(t)
	r.typeIntoDone()
	r.enqueue("y")
	r.clock.Advance(100 * time.Millisecond)
	r.observe(pane, coretest.Working, r.clock.Now())
	r.clock.Advance(100 * time.Millisecond)
	r.observe(pane, coretest.Done, r.clock.Now())
	r.step()
	if got := r.entryState("q1"); got != "" {
		t.Fatalf("x is %q, want removed as taken", got)
	}
	r.clock.Advance(500 * time.Millisecond)
	r.step()
	r.wantSent("x")
	r.clock.Advance(500 * time.Millisecond)
	r.step()
	r.step()
	r.wantSent("x", "y")
}

// The worker reads done before the done event is handled: the rest counts from
// when the pane was last seen busy, not from the working event.
func TestTheEntryAfterAFastTurnRestsFromTheDoneTheReadShows(t *testing.T) {
	r := newRig(t)
	r.typeIntoDone()
	r.enqueue("y")
	r.clock.Advance(100 * time.Millisecond)
	r.observe(pane, coretest.Working, r.clock.Now())
	r.clock.Advance(800 * time.Millisecond)
	r.status(coretest.Done)
	r.step()
	if got := r.entryState("q1"); got != "" {
		t.Fatalf("x is %q, want removed as taken", got)
	}
	r.clock.Advance(900 * time.Millisecond)
	r.step()
	r.wantSent("x")
	r.clock.Advance(100 * time.Millisecond)
	r.step()
	r.wantSent("x", "y")
}

// A harness that writes its done record again more often than the rest, after
// a turn whose working only the events saw and whose done event is not
// handled, must not hold the next entry for ever, nor type it before the rest
// from the done the read showed.
func TestDoneWrittenAgainFasterThanTheRestStillLetsTheNextEntryIn(t *testing.T) {
	r := newRig(t)
	r.typeIntoDone()
	r.enqueue("y")
	r.clock.Advance(100 * time.Millisecond)
	r.observe(pane, coretest.Working, r.clock.Now())
	r.clock.Advance(800 * time.Millisecond)
	r.status(coretest.Done)
	r.step()
	for i := range 20 {
		r.clock.Advance(500 * time.Millisecond)
		r.status(coretest.Done)
		r.step()
		if i == 0 {
			r.wantSent("x")
		}
	}
	r.wantSent("x", "y")
}

// A turn the reads missed, whose events are handled only after a wake typed
// later is left unsent: done written again after the wake is no move since it.
func TestAMissedTurnHandledLateIsNoMoveSinceTheNextTyping(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Done)
	r.step()
	r.clock.Advance(time.Minute)
	r.send("orch")
	working := r.clock.Now()
	r.clock.Advance(100 * time.Millisecond)
	r.status(coretest.Done)
	done := r.clock.Now()
	r.clock.Advance(6 * time.Second)
	r.step()
	if n := len(r.be.SentText()); n != 1 {
		t.Fatalf("typed %d wakes, want the first", n)
	}
	r.clock.Advance(time.Second)
	r.status(coretest.Done)
	r.observe(pane, coretest.Working, working)
	r.observe(pane, coretest.Done, done)
	r.step()
	r.clock.Advance(time.Minute)
	r.send("orch")
	r.clock.Advance(time.Minute)
	r.step()
	if n := len(r.be.SentText()); n != 1 {
		t.Fatalf("typed %d wakes, want only the first", n)
	}
}
