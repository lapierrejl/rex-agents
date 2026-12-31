package cli_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
)

func TestInterruptRefusesAnEmptyPrompt(t *testing.T) {
	r := newRig(t)
	res := r.run("interrupt", "-w", "worker", "")
	if exitCode(res.err) != 1 || res.err.Error() != "PROMPT is empty: leave it out to only stop the agent" {
		t.Fatalf("err %v", res.err)
	}
}

func TestInterruptWithAPromptQueuesItAndSendsNoMail(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	r.state(w, "working", r.clock.Now())
	r.tick = func(now time.Time) {
		if len(r.be.SentKeys()) > 0 {
			r.state(w, "idle", now)
		}
	}
	res := r.run("interrupt", "-w", "worker", "do this instead")
	if res.err != nil {
		t.Fatalf("%v %s", res.err, res.out)
	}
	entries, err := r.queue.List(bg, w)
	if err != nil || len(entries) != 1 || entries[0].Text != "do this instead" {
		t.Fatalf("queued %+v, %v", entries, err)
	}
	unread, err := r.mail.Unread(bg, w)
	if err != nil || len(unread) != 0 {
		t.Fatalf("mail %+v, %v", unread, err)
	}
	if typed := r.be.SentText(); len(typed) != 0 {
		t.Fatalf("typed into the pane: %+v", typed)
	}
}

func TestInterruptSaysThePromptWaitsBehindTextItCannotClearAndListsTheEntriesBehindIt(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	cfg := config.Defaults()
	claude := cfg.Agents["claude"]
	claude.ClearInputKeys = nil
	cfg.Agents["claude"] = claude
	r.deps.Config = cfg
	r.deps.Adapters, _ = agent.NewRegistry(cfg)
	r.be.SetScreen(w, screenFile(t, "claude_typed.vt"))
	older, err := r.queue.Add(bg, w, core.Entry{Text: "the stale plan", QueuedAt: r.clock.Now()})
	if err != nil {
		t.Fatal(err)
	}
	r.state(w, "working", r.clock.Now())
	r.tick = func(now time.Time) {
		if len(r.be.SentKeys()) > 0 {
			r.state(w, "idle", now)
		}
	}
	res := r.run("interrupt", "-w", "worker", "do this instead")
	if res.err != nil {
		t.Fatalf("%v %s", res.err, res.out)
	}
	for _, want := range []string{
		"agents.claude has no clear_input_keys: the prompt waits until the box is empty",
		"first in its queue",
		older.ID + "  waiting  the stale plan",
	} {
		if !strings.Contains(res.out, want) {
			t.Errorf("output lacks %q:\n%s", want, res.out)
		}
	}
}

// workingThenIdleOnKey sets w working, and idle once a key has been sent;
// then runs once, before w turns idle, so the command cannot overtake it.
func (r *rig) workingThenIdleOnKey(w backend.PaneRef, then func()) {
	r.state(w, "working", r.clock.Now())
	r.tick = func(now time.Time) {
		if len(r.be.SentKeys()) > 0 {
			if then != nil {
				then()
				then = nil
			}
			r.state(w, "idle", now)
		}
	}
}

func TestInterruptWhoseQueueFillsDuringTheStopExitsFive(t *testing.T) {
	r := newRig(t)
	_, w := r.wired()
	r.workingThenIdleOnKey(w, func() {
		for range r.cfg.Limits.QueueEntries {
			if _, err := r.queue.Add(bg, w, core.Entry{Text: "raced in", QueuedAt: r.clock.Now()}); err != nil {
				t.Error(err)
			}
		}
	})
	res := r.run("interrupt", "-w", "worker", "do this instead")
	if exitCode(res.err) != cli.ExitStopped || !strings.Contains(res.err.Error(), "the agent was stopped, but the prompt was not queued") {
		t.Fatalf("exit %d, err %v", exitCode(res.err), res.err)
	}
}

// clearFails is a backend whose second SendKey, the clear, fails.
type clearFails struct {
	*scripted
	calls int
}

func (c *clearFails) SendKey(ctx context.Context, p backend.PaneRef, keys ...string) error {
	if c.calls++; c.calls > 1 {
		return errors.New("send-key failed")
	}
	return c.scripted.SendKey(ctx, p, keys...)
}

func TestInterruptWhoseClearFailsGivesTheQueuedID(t *testing.T) {
	for _, asJSON := range []string{"--json=false", "--json=true"} {
		t.Run(asJSON, func(t *testing.T) {
			r := newRig(t)
			_, w := r.wired()
			r.deps.Backend = &clearFails{scripted: r.be}
			r.be.SetScreen(w, screenFile(t, "claude_typed.vt"))
			r.workingThenIdleOnKey(w, nil)
			res := r.run("interrupt", "-w", "worker", asJSON, "do this instead")
			entries, err := r.queue.List(bg, w)
			if err != nil || len(entries) != 1 {
				t.Fatalf("queued %+v, %v", entries, err)
			}
			id := entries[0].ID
			if exitCode(res.err) != cli.ExitStopped || !strings.Contains(res.err.Error(), "queued as "+id) {
				t.Fatalf("exit %d, err %v", exitCode(res.err), res.err)
			}
			want := "queued " + id + " for"
			if asJSON == "--json=true" {
				want = `"id": "` + id + `"`
			}
			if !strings.Contains(res.out, want) {
				t.Fatalf("output lacks %q:\n%s", want, res.out)
			}
		})
	}
}
