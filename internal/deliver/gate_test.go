package deliver_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/coretest"
	"github.com/lapierrejl/rex-agents/internal/deliver"
)

func (r *rig) auditGates() *[]deliver.Gated {
	var got []deliver.Gated
	r.d.AuditGate = func(_ context.Context, g deliver.Gated) { got = append(got, g) }
	return &got
}

// stall queues text from by, types it, and lets the stall window pass.
func (r *rig) stall(by string) core.Entry {
	r.status(coretest.Idle)
	e, err := r.queue.Add(ctx, pane, core.Entry{Text: "go", By: by, QueuedAt: r.clock.Now()})
	if err != nil {
		r.t.Fatal(err)
	}
	r.clock.Advance(2 * time.Second)
	r.step()
	r.clock.Advance(6 * time.Second)
	r.step()
	if got := r.entryState(e.ID); got != core.EntryStalled {
		r.t.Fatalf("entry is %q, want stalled", got)
	}
	return e
}

func (r *rig) unread(p backend.PaneRef) []string {
	ms, err := r.mail.Unread(ctx, p)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, m := range ms {
		out = append(out, m.Subject)
	}
	return out
}

func TestStalledThenUnstalledVerdictsAreAudited(t *testing.T) {
	r := newRig(t)
	gates := r.auditGates()
	e := r.stall("")
	r.status(coretest.Working)
	r.step()
	want := []deliver.Gated{
		{Pane: pane, Verdict: deliver.VerdictStalled, EntryID: e.ID, State: core.State("idle")},
		{Pane: pane, Verdict: deliver.VerdictUnstalled, EntryID: e.ID, State: core.State("working")},
	}
	if !reflect.DeepEqual(*gates, want) {
		t.Fatalf("verdicts %+v, want %+v", *gates, want)
	}
}

func TestTakenVerdictIsAudited(t *testing.T) {
	r := newRig(t)
	gates := r.auditGates()
	r.status(coretest.Idle)
	e := r.enqueue("go")
	r.clock.Advance(2 * time.Second)
	r.step()
	r.status(coretest.Working)
	r.step()
	want := []deliver.Gated{{Pane: pane, Verdict: deliver.VerdictTaken, EntryID: e.ID, State: core.State("working")}}
	if !reflect.DeepEqual(*gates, want) {
		t.Fatalf("verdicts %+v, want %+v", *gates, want)
	}
}

func TestAStalledEntryMailsThePaneThatQueuedIt(t *testing.T) {
	r := newRig(t)
	r.be.AddPane(orch, "boss", 1)
	e := r.stall("boss")
	ms, _ := r.mail.Unread(ctx, orch)
	if len(ms) != 1 || ms[0].Subject != "queue "+e.ID+" stalled" || ms[0].From.Pane != pane || ms[0].From.Label != "worker" {
		t.Fatalf("mail %+v", ms)
	}
	for _, want := range []string{"worker", "capture-pane -w worker", "queue ls -w worker", "queue rm " + e.ID} {
		if !strings.Contains(ms[0].Body, want) {
			t.Errorf("body %q lacks %q", ms[0].Body, want)
		}
	}
	r.clock.Advance(time.Minute)
	r.step()
	if got := r.unread(orch); len(got) != 1 {
		t.Fatalf("%d mails after more steps, want 1", len(got))
	}
}

func TestAStalledEntryQueuedByShortIDMailsThatPane(t *testing.T) {
	r := newRig(t)
	long := backend.PaneRef{Host: "local", Session: "s", Pane: "block:01a2674b-4548"}
	r.be.AddPane(long, "", 1)
	r.stall("74b-4548")
	if got := r.unread(long); len(got) != 1 {
		t.Fatalf("mails %v", got)
	}
}

func TestAStalledEntryWithNoOneToMailSendsNothing(t *testing.T) {
	other := backend.PaneRef{Host: "local", Session: "s", Pane: "p2"}
	for name, setup := range map[string]struct {
		by    string
		panes func(*rig)
	}{
		"no By":         {"", func(r *rig) { r.be.AddPane(orch, "boss", 1) }},
		"By names none": {"gone", func(r *rig) { r.be.AddPane(orch, "boss", 1) }},
		"By names two": {"boss", func(r *rig) {
			r.be.AddPane(orch, "boss", 1)
			r.be.AddPane(other, "boss", 1)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			setup.panes(r)
			r.stall(setup.by) // fails the test on an Advance error
			for _, p := range []backend.PaneRef{orch, other, pane} {
				if got := r.unread(p); len(got) != 0 {
					t.Fatalf("%v got mail %v", p, got)
				}
			}
		})
	}
}

func TestATakenEntryMailsNoOne(t *testing.T) {
	r := newRig(t)
	r.be.AddPane(orch, "boss", 1)
	r.status(coretest.Idle)
	if _, err := r.queue.Add(ctx, pane, core.Entry{Text: "go", By: "boss", QueuedAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(2 * time.Second)
	r.step()
	r.status(coretest.Working)
	r.step()
	r.clock.Advance(time.Minute)
	r.step()
	if got := r.unread(orch); len(got) != 0 {
		t.Fatalf("mails %v", got)
	}
}

// queuedBy adds an entry queued by the pane labelled "boss" and returns it.
func (r *rig) queuedBy(by string) core.Entry {
	e, err := r.queue.Add(ctx, pane, core.Entry{Text: "go", By: by, QueuedAt: r.clock.Now()})
	if err != nil {
		r.t.Fatal(err)
	}
	return e
}

// wantOneStallReport checks that exactly one stalled line was audited and one
// mail reached the boss pane.
func (r *rig) wantOneStallReport(gates []deliver.Gated, e core.Entry) {
	r.t.Helper()
	var stalled int
	for _, g := range gates {
		if g.Verdict == deliver.VerdictStalled && g.EntryID == e.ID && g.Pane == pane {
			stalled++
		}
	}
	if stalled != 1 {
		r.t.Fatalf("%d stalled audit lines in %+v, want 1", stalled, gates)
	}
	if got := r.unread(orch); !reflect.DeepEqual(got, []string{"queue " + e.ID + " stalled"}) {
		r.t.Fatalf("mails %v, want one", got)
	}
}

func TestAnEnterHeldBackOnABlockedScreenReportsTheStall(t *testing.T) {
	s := newSubmitRig(t)
	s.be.AddPane(orch, "boss", 1)
	gates := s.auditGates()
	s.status(coretest.Idle)
	e := s.queuedBy("boss")
	s.clock.Advance(time.Second)
	out := s.stepAsync(ctx)
	s.screenBlocked.Store(true)
	s.clock.Advance(submitDelay)
	s.finish(out)
	if s.keys() != 0 {
		t.Fatal("Enter pressed")
	}
	s.wantOneStallReport(*gates, e)
}

func TestAFailedSendReportsTheStall(t *testing.T) {
	r := newRig(t)
	r.be.AddPane(orch, "boss", 1)
	gates := r.auditGates()
	r.status(coretest.Idle)
	e := r.queuedBy("boss")
	r.clock.Advance(2 * time.Second)
	r.be.sendErr = errors.New("pane gone")
	if _, err := r.d.Advance(ctx, pane); err == nil {
		t.Fatal("want the send error")
	}
	r.wantOneStallReport(*gates, e)
}

func TestRecoveryReportsAnEntryItStalls(t *testing.T) {
	r := newRig(t)
	r.be.AddPane(orch, "boss", 1)
	gates := r.auditGates()
	r.status(coretest.Idle)
	e := r.queuedBy("boss")
	if err := r.queue.Update(ctx, e.MarkTyped(r.clock.Now())); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantOneStallReport(*gates, e)
	if err := r.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantOneStallReport(*gates, e) // a second start reports nothing more
}

func TestRecoveryStartsEvenWhenTheQueuerCannotBeMailed(t *testing.T) {
	r := newRig(t)
	r.status(coretest.Idle)
	e := r.queuedBy("gone")
	if err := r.queue.Update(ctx, e.MarkTyped(r.clock.Now())); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.entryState(e.ID); got != core.EntryStalled {
		t.Fatalf("entry is %q", got)
	}
}

func TestTheMailQuotesALabelWithSpaces(t *testing.T) {
	r := newRig(t)
	r.be.AddPane(orch, "boss", 1)
	r.be.AddPane(pane, "my worker's pane", 100)
	r.stall("boss")
	ms, _ := r.mail.Unread(ctx, orch)
	if len(ms) != 1 {
		t.Fatalf("mails %+v", ms)
	}
	for _, want := range []string{`capture-pane -w 'my worker'\''s pane'`, `queue ls -w 'my worker'\''s pane'`} {
		if !strings.Contains(ms[0].Body, want) {
			t.Errorf("body %q lacks %s", ms[0].Body, want)
		}
	}
}
