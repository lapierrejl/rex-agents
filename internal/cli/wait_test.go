package cli_test

import (
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// script runs each step once the clock reaches its time, as the watcher and
// the agent would while a command waits.
type script []struct {
	at time.Duration
	do func(now time.Time)
}

func (r *rig) play(s script) {
	start, next := r.clock.Now(), 0
	r.tick = func(now time.Time) {
		for next < len(s) && !now.Before(start.Add(s[next].at)) {
			s[next].do(now)
			next++
		}
	}
}

func (r *rig) state(w backend.PaneRef, state string, at time.Time) {
	r.be.SetStatus(w, &backend.StatusRecord{App: "claude-code", State: state, OwnerPID: 7, UpdatedAt: at})
}

// typed, taken and stalled do what the watcher does to an entry.
func (r *rig) typed(id string, now time.Time) {
	_, e, _, err := r.queue.Find(bg, id)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.queue.Claim(bg, e.MarkTyped(now)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) taken(id string, now time.Time) {
	if _, _, err := r.queue.Remove(bg, id, store.Taken, now); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) stalled(id string) {
	_, e, _, err := r.queue.Find(bg, id)
	if err != nil {
		r.t.Fatal(err)
	}
	e.State = core.EntryStalled
	if err := r.queue.Update(bg, e); err != nil {
		r.t.Fatal(err)
	}
}

// turn is the watcher typing id, taking it, and the agent working and
// finishing, from off on. The entry is taken while the record still shows the
// turn before, as when a turn hook is seen before Rex's record moves.
func (r *rig) turn(w backend.PaneRef, id string, off time.Duration) script {
	return script{
		{off + time.Second, func(now time.Time) { r.typed(id, now) }},
		{off + 2*time.Second, func(now time.Time) { r.taken(id, now) }},
		{off + 3*time.Second, func(now time.Time) { r.state(w, "working", now) }},
		{off + 4*time.Second, func(now time.Time) { r.state(w, "done", now) }},
	}
}

func TestQueueWaitIgnoresTheDoneOfTheTurnBefore(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	t0 := r.clock.Now()
	r.state(w, "done", t0)

	// agent-state keeps saying what the pane is now.
	if res := r.run("wait-for", "agent-state", "-w", "worker", "--until", "done"); res.err != nil || res.out != "done\n" || !r.clock.Now().Equal(t0) {
		t.Fatalf("agent-state: %v %q at %v", res.err, res.out, r.clock.Now().Sub(t0))
	}

	// The old done is sent again after the typing and before working: a
	// record that repeats its state moves UpdatedAt without a new turn.
	s := r.turn(w, "q1", 0)
	s = append(s[:1:1], append(script{{1500 * time.Millisecond, func(now time.Time) { r.state(w, "done", now) }}}, s[1:]...)...)
	r.play(s)
	res := r.run("queue", "-w", "worker", "--wait", "--until", "done", "go")
	if res.err != nil || res.out != "queued q1 for "+w.Pane+"\ndone\n" {
		t.Fatalf("%v %q", res.err, res.out)
	}
	if at := r.clock.Now().Sub(t0); at < 4*time.Second {
		t.Fatalf("returned at %v, before the turn q1 started had ended", at)
	}
}

func TestEntryWaitIsForItsOwnTurn(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	r.state(w, "done", r.clock.Now())
	for _, text := range []string{"one", "two"} {
		if _, err := r.queue.Add(bg, w, core.Entry{Text: text, QueuedAt: r.clock.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	t0 := r.clock.Now()
	r.play(append(r.turn(w, "q1", 0), r.turn(w, "q2", 4*time.Second)...))
	res := r.run("wait-for", "entry", "q2", "--json")
	m := decode(t, res.out)
	if res.err != nil || m["state"] != "done" || m["entry"] != "taken" || m["pane"] != w.Pane {
		t.Fatalf("%v %s", res.err, res.out)
	}
	if at := r.clock.Now().Sub(t0); at < 8*time.Second {
		t.Fatalf("returned at %v, on q1's turn", at)
	}
}

func TestEntryWaitEnds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		args   []string
		script func(r *rig, w backend.PaneRef) script
		code   int
		out    string
	}{
		{"removed before typing", "working", nil, func(r *rig, w backend.PaneRef) script {
			return script{{time.Second, func(time.Time) {
				if err := r.deps.Deliverer.RemoveEntry(bg, "q1"); err != nil {
					t.Fatal(err)
				}
			}}}
		}, cli.ExitFailed, "q1 was removed before it was typed"},
		{"stalled", "working", nil, func(r *rig, w backend.PaneRef) script {
			return script{
				{time.Second, func(now time.Time) { r.typed("q1", now) }},
				{2 * time.Second, func(time.Time) { r.stalled("q1") }},
			}
		}, cli.ExitFailed, "q1 stalled: typed at"},
		{"blocked while queued", "blocked", []string{"--json"}, nil, 0, `"entry": "waiting"`},
		{"pane gone", "working", nil, func(r *rig, w backend.PaneRef) script {
			return script{{time.Second, func(time.Time) {
				if err := r.be.ClosePane(bg, w); err != nil {
					t.Fatal(err)
				}
			}}}
		}, cli.ExitFailed, "pane " + "block:aaaa1111 is gone"},
		{"timeout", "working", []string{"--timeout", "2000"}, nil, cli.ExitTimeout, "timed out; q1 is waiting"},
		// An older watcher keeps no finished records, and drops them when it writes.
		{"left with no record", "working", nil, func(r *rig, w backend.PaneRef) script {
			return script{{time.Second, func(time.Time) {
				if err := r.queue.Drop(bg, w); err != nil {
					t.Fatal(err)
				}
			}}}
		}, cli.ExitFailed, "q1 left the queue with no record"},
		{"unknown id", "working", []string{"--until", "done"}, nil, cli.ExitFailed, "no such queue entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			_, w := r.wired()
			r.state(w, tc.status, r.clock.Now())
			if _, err := r.queue.Add(bg, w, core.Entry{Text: "x", QueuedAt: r.clock.Now()}); err != nil {
				t.Fatal(err)
			}
			if tc.script != nil {
				r.play(tc.script(r, w))
			}
			id := "q1"
			if tc.name == "unknown id" {
				id = "q9"
			}
			res := r.run(append([]string{"wait-for", "entry", id}, tc.args...)...)
			got := res.out
			if res.err != nil {
				got = res.err.Error()
			}
			if exitCode(res.err) != tc.code || !strings.Contains(got, tc.out) {
				t.Fatalf("exit %d: %q, want %d %q", exitCode(res.err), got, tc.code, tc.out)
			}
		})
	}
}

func TestEntryWaitAfterAStallEndsWithTheTurn(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	r.state(w, "done", r.clock.Now())
	if _, err := r.queue.Add(bg, w, core.Entry{Text: "x", QueuedAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	r.play(script{
		{time.Second, func(now time.Time) { r.typed("q1", now) }},
		{2 * time.Second, func(time.Time) { r.stalled("q1") }},
	})
	if res := r.run("wait-for", "entry", "q1"); exitCode(res.err) != cli.ExitFailed {
		t.Fatalf("%v", res.err)
	}
	// The pane started the turn late: the watcher unstalls q1.
	r.state(w, "working", r.clock.Now())
	r.taken("q1", r.clock.Now())
	t0 := r.clock.Now()
	r.play(script{{3 * time.Second, func(now time.Time) { r.state(w, "done", now) }}})
	res := r.run("wait-for", "entry", "q1")
	if res.err != nil || res.out != "done\n" || r.clock.Now().Sub(t0) < 3*time.Second {
		t.Fatalf("%v %q at %v", res.err, res.out, r.clock.Now().Sub(t0))
	}
}

func TestQueueWaitFlags(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	r.state(w, "blocked", r.clock.Now())
	res := r.run("queue", "-w", "worker", "--json", "x")
	if m := decode(t, res.out); res.err != nil || m["id"] != "q1" || m["pane"] != w.Pane || len(m) != 2 {
		t.Fatalf("%v %s", res.err, res.out)
	}
	res = r.run("queue", "-w", "worker", "--wait", "--json", "y")
	if m := decode(t, res.out); res.err != nil || m["id"] != "q2" || m["state"] != "blocked" || m["entry"] != "waiting" {
		t.Fatalf("%v %s", res.err, res.out)
	}
	if res := r.run("queue", "-w", "worker", "--timeout", "5", "z"); exitCode(res.err) != cli.ExitFailed || !strings.Contains(res.err.Error(), "need --wait") {
		t.Fatalf("%v", res.err)
	}
}

func TestEntryWaitEndsWhenALaterEntryIsTyped(t *testing.T) {
	// q2 is seen while still queued, or only once taken.
	for _, takenAt := range []time.Duration{5 * time.Second, 4 * time.Second} {
		r := newRig(t)
		_, w := r.wired()
		r.state(w, "done", r.clock.Now())
		for _, text := range []string{"one", "two"} {
			if _, err := r.queue.Add(bg, w, core.Entry{Text: text, QueuedAt: r.clock.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		t0 := r.clock.Now()
		r.play(script{
			{time.Second, func(now time.Time) { r.typed("q1", now) }},
			{2 * time.Second, func(now time.Time) { r.state(w, "working", now); r.taken("q1", now) }},
			// q1's done is too short for any poll to see: q2 is typed on it at once.
			{4 * time.Second, func(now time.Time) {
				r.state(w, "done", now)
				r.typed("q2", now)
				r.state(w, "working", now)
			}},
			{takenAt, func(now time.Time) { r.taken("q2", now) }},
			{6 * time.Second, func(now time.Time) { r.state(w, "done", now) }},
		})
		res := r.run("wait-for", "entry", "q1", "--json")
		m := decode(t, res.out)
		if res.err != nil || m["state"] != "done" || m["entry"] != "taken" {
			t.Fatalf("q2 taken at %v: %v %s", takenAt, res.err, res.out)
		}
		if at := r.clock.Now().Sub(t0); at < 4*time.Second || at >= 6*time.Second {
			t.Fatalf("q2 taken at %v: returned at %v, want when q2 was typed, before q2's turn ended", takenAt, at)
		}
	}
}

func TestEntryWaitOnATurnThatHasAlreadyEnded(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	r.state(w, "done", r.clock.Now())
	if _, err := r.queue.Add(bg, w, core.Entry{Text: "x", QueuedAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(time.Second)
	r.typed("q1", r.clock.Now())
	r.clock.Advance(time.Second)
	r.state(w, "working", r.clock.Now())
	r.taken("q1", r.clock.Now())
	r.clock.Advance(time.Second)
	r.state(w, "done", r.clock.Now())
	// This wait starts after the turn, as a second wait or a later slice of a
	// wait on another machine does: it cannot have seen the turn start.
	t0 := r.clock.Now()
	res := r.run("wait-for", "entry", "q1", "--timeout", "5000")
	if res.err != nil || res.out != "done\n" || !r.clock.Now().Equal(t0) {
		t.Fatalf("%v %q at %v", res.err, res.out, r.clock.Now().Sub(t0))
	}
}
