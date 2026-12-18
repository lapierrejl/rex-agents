package deliver_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/coretest"
	"github.com/lapierrejl/rex-agents/internal/deliver"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// remoteRig is a rig on machine "pop" that knows machine "mac".
func remoteRig(t *testing.T, answer func(remote.Call) (remote.Reply, error)) (*rig, *remote.Fake) {
	r := newRig(t)
	peer := &remote.Fake{Answer: answer}
	r.d.Self = "pop"
	r.m.Directory = knows(peer)
	r.m.own = "h-pop"
	r.d.Outbox = newOutbox(r, peer, time.Minute)
	return r, peer
}

// knows looks machines up as wire does: [hosts] holds mac, and the rest come
// from p's labels.
func knows(p remote.Hosts) remote.Directory {
	return remote.Directory{Config: remoteConfig(), Hosts: p, Routes: &remote.MemoryRoutes{}}
}

func remoteConfig() config.Config {
	cfg := config.Defaults()
	cfg.Host.Name = "pop"
	cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example"}}
	return cfg
}

func newOutbox(r *rig, peer remote.Peer, timeout time.Duration) *outbox.Outbox {
	cfg := remoteConfig()
	o := outbox.FromConfig(cfg)
	o.Store, o.Peer, o.Clock, o.Timeout = memory.NewOutbox(cfg.Rules()), peer, r.clock, timeout
	o.Machines = knows(peer.(remote.Hosts))
	o.Mail, o.Backend, o.Audit = r.mail, r.be, func(context.Context, outbox.Event) {}
	return &o
}

// held is the mail held for mac, by name or by its host id.
func held(t *testing.T, o *outbox.Outbox) []store.HeldMail {
	t.Helper()
	all, err := o.Store.Held(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.HeldMail
	for _, ms := range all {
		for _, m := range ms {
			if m.Host == "mac" {
				out = append(out, m)
			}
		}
	}
	return out
}

// round runs a round for every file with mail held in it.
func round(t *testing.T, o *outbox.Outbox) {
	t.Helper()
	files, err := o.Held(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, err := o.Round(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
}

func verdicts(gates []deliver.Gated, id string) []string {
	var out []string
	for _, g := range gates {
		if g.EntryID == id && g.Pane == pane {
			out = append(out, g.Verdict)
		}
	}
	return out
}

func TestAStallQueuedFromAnotherMachineMailsItOnceThroughPeer(t *testing.T) {
	r, peer := remoteRig(t, nil)
	gates := r.auditGates()
	e := r.stall("boss@mac")
	r.clock.Advance(time.Minute)
	r.step()

	calls := peer.Calls()
	if len(calls) != 1 {
		t.Fatalf("%d Peer calls, want 1: %+v", len(calls), calls)
	}
	c := calls[0]
	from := c.From
	from.MessageID = ""
	if c.To.Name != "mac" || from != (remote.Origin{Host: "pop", Pane: pane.Pane, Label: "worker"}) {
		t.Fatalf("call to %+v from %+v", c.To, c.From)
	}
	r2, peer2 := remoteRig(t, nil)
	r2.stall("boss@mac")
	if id, id2 := c.From.MessageID, peer2.Calls()[0].From.MessageID; id == "" || id == id2 {
		t.Fatalf("message ids %q and %q, want two fresh ones", id, id2)
	}
	if len(c.Argv) != 4 || !reflect.DeepEqual(c.Argv[:3], []string{"send-agent-message", "--subject=queue " + e.ID + " stalled", "--window=boss"}) {
		t.Fatalf("argv %q", c.Argv)
	}
	body := c.Argv[3]
	for _, want := range []string{
		"Pane worker@pop did not take queue entry " + e.ID,
		"`rex-agents capture-pane -w worker@pop`",
		"`rex-agents queue ls --host pop`",
		"`rex-agents queue rm " + e.ID + " --host pop`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body %q lacks %q", body, want)
		}
	}
	if got := verdicts(*gates, e.ID); !reflect.DeepEqual(got, []string{deliver.VerdictStalled}) {
		t.Fatalf("audit %v", got)
	}
	if got := r.unread(orch); len(got) != 0 {
		t.Fatalf("local mail %v", got)
	}
}

func TestAStallQueuedFromOutsideAPaneOnAnotherMachineIsSkippedAndAudited(t *testing.T) {
	r, peer := remoteRig(t, nil)
	gates := r.auditGates()
	e := r.stall("@mac")
	if n := len(peer.Calls()); n != 0 {
		t.Fatalf("%d Peer calls, want 0", n)
	}
	if got := verdicts(*gates, e.ID); !reflect.DeepEqual(got, []string{deliver.VerdictStalled, deliver.VerdictMailSkipped}) {
		t.Fatalf("audit %v", got)
	}
}

func TestARefusedRemoteStallMailIsAuditedOnceAndNotRetried(t *testing.T) {
	for name, answer := range map[string]func(remote.Call) (remote.Reply, error){
		"no reply line": func(remote.Call) (remote.Reply, error) {
			return remote.Reply{}, &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "unknown command"}
		},
		"refused": func(remote.Call) (remote.Reply, error) { return remote.Reply{Exit: 1, Stderr: "no such pane"}, nil },
	} {
		t.Run(name, func(t *testing.T) {
			r, peer := remoteRig(t, answer)
			gates := r.auditGates()
			e := r.stall("boss@mac") // fails the test on an Advance error
			for range 3 {
				r.clock.Advance(time.Minute)
				r.step()
			}
			if got := r.entryState(e.ID); got != "stalled" {
				t.Fatalf("entry is %q, want stalled", got)
			}
			if n := len(peer.Calls()); n != 1 {
				t.Fatalf("%d Peer calls, want 1", n)
			}
			if got := verdicts(*gates, e.ID); !reflect.DeepEqual(got, []string{deliver.VerdictStalled, deliver.VerdictMailFailed}) {
				t.Fatalf("audit %v", got)
			}
			if h := held(t, r.d.Outbox); len(h) != 0 {
				t.Fatalf("held %+v", h)
			}
			if got := r.unread(orch); len(got) != 0 {
				t.Fatalf("mailed %v", got)
			}
		})
	}
}

func TestARemoteStallMailThatCannotReachTheMachineIsHeldThenDeliveredOnce(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	r, peer := remoteRig(t, func(remote.Call) (remote.Reply, error) {
		if down.Load() {
			return remote.Reply{}, &remote.UnreachableError{Err: &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "connection refused"}}
		}
		return remote.Reply{}, nil
	})
	gates := r.auditGates()
	e := r.stall("boss@mac")
	h := held(t, r.d.Outbox)
	if len(h) != 1 || !h[0].Stall || h[0].Target != "boss" || h[0].From.Pane != pane.Pane {
		t.Fatalf("held %+v", h)
	}
	if got := verdicts(*gates, e.ID); !reflect.DeepEqual(got, []string{deliver.VerdictStalled}) {
		t.Fatalf("audit %v", got)
	}
	down.Store(false)
	for range 2 {
		round(t, r.d.Outbox)
	}
	calls := peer.Calls()
	if len(calls) != 2 || calls[0].From.MessageID != calls[1].From.MessageID {
		t.Fatalf("calls %+v, want two with one message id", calls)
	}
	if h := held(t, r.d.Outbox); len(h) != 0 {
		t.Fatalf("still held %+v", h)
	}
	if got := r.entryState(e.ID); got != "stalled" {
		t.Fatalf("entry is %q, want stalled", got)
	}
}

func TestARemoteStallMailRefusedAfterBeingHeldTellsNobody(t *testing.T) {
	var refuse atomic.Bool
	r, _ := remoteRig(t, func(remote.Call) (remote.Reply, error) {
		if refuse.Load() {
			return remote.Reply{Exit: 1, Stderr: "no such pane"}, nil
		}
		return remote.Reply{}, remote.ErrUnknownOutcome
	})
	r.be.AddPane(orch, "boss", 1)
	var events []outbox.Event
	r.d.Outbox.Audit = func(_ context.Context, e outbox.Event) { events = append(events, e) }
	r.d.Outbox.Mail, r.d.Outbox.Backend = r.mail, r.be
	r.stall("boss@mac")
	refuse.Store(true)
	round(t, r.d.Outbox)
	if len(events) != 2 || events[0].Action != outbox.ActionHeld || events[1].Action != outbox.ActionRefused {
		t.Fatalf("audit %+v", events)
	}
	for _, p := range []backend.PaneRef{pane, orch} {
		if got := r.unread(p); len(got) != 0 {
			t.Fatalf("%s was mailed %v", p.Pane, got)
		}
	}
}

func TestALocalStallOnAMachineWithHostsMailsLocally(t *testing.T) {
	r, peer := remoteRig(t, func(remote.Call) (remote.Reply, error) { return remote.Reply{}, errors.New("unexpected") })
	r.be.AddPane(orch, "boss", 1)
	r.stall("boss")
	if n := len(peer.Calls()); n != 0 {
		t.Fatalf("%d Peer calls, want 0", n)
	}
	if got := r.unread(orch); len(got) != 1 {
		t.Fatalf("local mail %v", got)
	}
}

func TestAStallQueuedFromALabelHostMailsItThere(t *testing.T) {
	r, peer := remoteRig(t, nil)
	peer.HostLabels = []string{"Studio"}
	r.stall("boss@studio")
	calls := peer.Calls()
	if len(calls) != 1 || calls[0].To.Name != "Studio" || calls[0].To.Server != "Studio" || calls[0].Argv[2] != "--window=boss" {
		t.Fatalf("calls %+v, want one to Studio for boss", calls)
	}
}

func TestAStallWhoseHostCannotBeLookedUpIsNotMailedHere(t *testing.T) {
	r, peer := remoteRig(t, nil)
	peer.LabelsErr = errors.New("rex is down")
	r.be.AddPane(orch, "boss@studio", 1)
	gates := r.auditGates()
	e := r.stall("boss@studio")
	if n := len(peer.Calls()); n != 0 || len(r.unread(orch)) != 0 {
		t.Fatalf("%d Peer calls, local mail %v; want neither", n, r.unread(orch))
	}
	if got := verdicts(*gates, e.ID); !reflect.DeepEqual(got, []string{deliver.VerdictStalled, deliver.VerdictMailFailed}) {
		t.Fatalf("audit %v", got)
	}
}

func TestAMachineWithNoHostNameMailsAStallToTheMachineItWasQueuedFromByItsID(t *testing.T) {
	r, peer := remoteRig(t, nil)
	r.d.Self = ""
	e := r.stall("boss@mac")
	calls := peer.Calls()
	if len(calls) != 1 || calls[0].To.Name != "mac" || calls[0].From.Host != "" {
		t.Fatalf("%+v", calls)
	}
	body := calls[0].Argv[3]
	for _, want := range []string{
		"Pane worker@h-pop did not take queue entry " + e.ID,
		"`rex-agents capture-pane -w worker@h-pop`",
		"`rex-agents queue ls --host h-pop`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body %q lacks %q", body, want)
		}
	}
}

// ctxPeer records the context of each call and, when block is set, answers
// only once that context ends, as a Peer does for a machine that is down.
type ctxPeer struct {
	remote.Fake
	block bool

	mu    sync.Mutex
	calls []context.Context
}

func (c *ctxPeer) Call(ctx context.Context, _ remote.Dest, _ remote.Origin, _ []string) (remote.Reply, error) {
	c.mu.Lock()
	c.calls = append(c.calls, ctx)
	c.mu.Unlock()
	if !c.block {
		return remote.Reply{}, nil
	}
	<-ctx.Done()
	return remote.Reply{}, ctx.Err()
}

func (c *ctxPeer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func TestTheRemoteStallMailIsBoundByTheRemoteTimeout(t *testing.T) {
	r, _ := remoteRig(t, nil)
	peer := &ctxPeer{}
	r.d.Outbox = newOutbox(r, peer, time.Hour)
	start := time.Now()
	r.stall("boss@mac")
	if peer.count() != 1 {
		t.Fatalf("%d Peer calls, want 1", peer.count())
	}
	dl, ok := peer.calls[0].Deadline()
	if !ok || dl.Before(start) || dl.After(time.Now().Add(time.Hour)) {
		t.Fatalf("deadline %v %v, want within an hour of the call", dl, ok)
	}
}

func TestRecoveryMailsQueuersOnADownMachineAtOnce(t *testing.T) {
	const timeout = 300 * time.Millisecond
	r, _ := remoteRig(t, nil)
	peer := &ctxPeer{block: true}
	r.d.Outbox = newOutbox(r, peer, timeout)
	panes := []backend.PaneRef{pane, {Host: "local", Session: "s", Pane: "p2"}, {Host: "local", Session: "s", Pane: "p3"}}
	for i, p := range panes {
		if i > 0 {
			r.be.AddPane(p, "", 100)
		}
		e, err := r.queue.Add(ctx, p, core.Entry{Text: "go", By: "boss@mac", QueuedAt: r.clock.Now()})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.queue.Update(ctx, e.MarkTyped(r.clock.Now())); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	if err := r.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took >= 2*timeout {
		t.Fatalf("Recover took %v for %d entries, want under %v", took, len(panes), 2*timeout)
	}
	if n, h := peer.count(), held(t, r.d.Outbox); n < 1 || n > len(panes) || len(h) != len(panes) {
		t.Fatalf("%d Peer calls and %d held, want at most %d calls and every mail held", n, len(h), len(panes))
	}
}

func TestAHeldEnterStopsMailingADownMachineWhenTheWatcherStops(t *testing.T) {
	s := newSubmitRig(t)
	peer := &ctxPeer{block: true}
	s.d.Self, s.d.Outbox = "pop", newOutbox(s.rig, peer, time.Minute)
	s.m.Directory = knows(peer)
	s.status(coretest.Idle)
	e := s.queuedBy("boss@mac")
	s.clock.Advance(time.Second)

	c, cancel := context.WithCancel(ctx)
	out := s.stepAsync(c)
	cancel()
	s.finish(out) // fails after 5 s, well inside the outbox timeout
	if peer.count() != 1 || s.entryState(e.ID) != core.EntryStalled {
		t.Fatalf("%d Peer calls, entry %s; want 1 call and stalled", peer.count(), s.entryState(e.ID))
	}
}

func TestAStallQueuedFromAMachineKnownByIDGoesToItAndNamesThisMachineByID(t *testing.T) {
	r, peer := remoteRig(t, nil)
	r.m.byID = map[string]remote.Machine{"h-mac": {ID: "h-mac", Name: "mac", Routes: []remote.Entry{{Host: config.Host{Name: "mac", Server: "mac.example"}}}}}
	r.status(coretest.Idle)
	// Queued while the machine was listed here as "old".
	e, err := r.queue.Add(ctx, pane, core.Entry{Text: "go", By: "boss@old", ByHostID: "h-mac", QueuedAt: r.clock.Now()})
	if err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(2 * time.Second)
	r.step()
	r.clock.Advance(6 * time.Second)
	r.step()
	calls := peer.Calls()
	if len(calls) != 1 || calls[0].To.Name != "mac" || calls[0].To.ID != "h-mac" || calls[0].Argv[2] != "--window=boss" {
		t.Fatalf("%+v", calls)
	}
	body := calls[0].Argv[3]
	for _, want := range []string{
		"Pane worker@pop did not take queue entry " + e.ID,
		"`rex-agents capture-pane -w worker@h-pop`",
		"`rex-agents queue ls --host h-pop`",
		"`rex-agents queue rm " + e.ID + " --host h-pop`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body %q lacks %q", body, want)
		}
	}
}

func TestAStallQueuedFromThisMachinesOwnIDMailsTheQueuerHere(t *testing.T) {
	r, peer := remoteRig(t, func(remote.Call) (remote.Reply, error) { return remote.Reply{}, errors.New("unexpected") })
	r.m.self = "h-pop"
	r.be.AddPane(orch, "boss", 1)
	r.status(coretest.Idle)
	if _, err := r.queue.Add(ctx, pane, core.Entry{Text: "go", By: "boss", ByHostID: "h-pop", QueuedAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(2 * time.Second)
	r.step()
	r.clock.Advance(6 * time.Second)
	r.step()
	if n := len(peer.Calls()); n != 0 {
		t.Fatalf("%d Peer calls, want 0", n)
	}
	if got := r.unread(orch); len(got) != 1 {
		t.Fatalf("local mail %v", got)
	}
}
