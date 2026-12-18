package hook_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/hook"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var (
	ctx  = context.Background()
	me   = backend.PaneRef{Host: "local", Session: "s", Pane: "block:me"}
	from = backend.PaneRef{Host: "local", Session: "s", Pane: "block:orch"}
	t0   = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
)

type rig struct {
	be    *fake.Fake
	mail  *memory.Mail
	marks *memory.Marks
	h     hook.Hook
	rules core.Rules
	clock *clock.Fake
}

func newRig(t *testing.T) *rig { return newRigWith(t, config.Defaults()) }

func newRigWith(t *testing.T, cfg config.Config) *rig {
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{be: fake.New(), mail: memory.NewMail(), marks: memory.NewMarks(), rules: cfg.Rules()}
	r.clock = clock.NewFake(t0)
	r.be.AddPane(me, "worker", 1)
	r.be.SetSelf(me)
	r.h = hook.Hook{Backend: r.be, Adapters: reg, Mail: r.mail, Marks: r.marks, Clock: r.clock, Rules: r.rules, PayloadBytes: cfg.Limits.HookPayloadBytes,
		Names: func(context.Context, []string) map[string]string { return map[string]string{} }}
	return r
}

func (r *rig) send(subject, body string) {
	_, err := r.mail.Send(ctx, me, store.Message{From: store.Sender{Pane: from, Label: "orch"}, Subject: subject, Body: body, SentAt: t0})
	if err != nil {
		panic(err)
	}
}

func (r *rig) run(harness, event string) string {
	out, err := r.h.Run(ctx, harness, event, strings.NewReader(`{"tool_name":"Bash"}`))
	if err != nil {
		panic(err)
	}
	return string(out)
}

func TestNoticeIsGivenOnceAndNeverCarriesMailText(t *testing.T) {
	r := newRig(t)
	r.send("SECRET SUBJECT", "SECRET BODY")
	out := r.run("claude", "PostToolUse")
	for _, want := range []string{`"hookEventName":"PostToolUse"`, "You have 1 unread message from orch", "rex-agents read-agent-messages --unread"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "SECRET") {
		t.Errorf("the notice is built from counts and names only: %s", out)
	}
	if again := r.run("claude", "PostToolUse"); again != "" {
		t.Errorf("announced once: %s", again)
	}
	r.send("s2", "b2")
	if out := r.run("claude", "UserPromptSubmit"); !strings.Contains(out, "2 unread messages") {
		t.Errorf("new mail is announced again: %s", out)
	}
}

func TestHookAndWakeShareOneNoticeMark(t *testing.T) {
	r := newRig(t)
	r.send("s", "b")
	_ = r.run("claude", "PostToolUse")
	sum, _ := r.mail.Summary(ctx, me)
	m, _ := r.marks.Get(ctx, me)
	if _, due := core.WakeAt(sum, m, r.rules); due {
		t.Fatal("a message the hook announced needs no wake")
	}

	// And the other way round: a wake already announced it.
	r2 := newRig(t)
	r2.send("s", "b")
	sum, _ = r2.mail.Summary(ctx, me)
	_ = r2.marks.Update(ctx, me, func(core.Marks) (core.Marks, error) {
		return core.Marks{}.Typed(core.Typing{Kind: core.TypeWake}, sum, t0), nil
	})
	if out := r2.run("claude", "PostToolUse"); out != "" {
		t.Errorf("a wake announced it: %s", out)
	}
}

func TestNothingToSay(t *testing.T) {
	r := newRig(t)
	if out := r.run("claude", "PostToolUse"); out != "" {
		t.Errorf("no mail: %s", out)
	}
	r.send("s", "b")
	for _, c := range []struct{ harness, event string }{
		{"omp", "PostToolUse"},     // no in-turn hook
		{"claude", "SessionStart"}, // cannot add context here
		{"nope", "PostToolUse"},    // not a harness
	} {
		if out := r.run(c.harness, c.event); out != "" {
			t.Errorf("%v: %s", c, out)
		}
	}
	if m, _ := r.marks.Get(ctx, me); m.NoticeMark != 0 {
		t.Errorf("nothing was announced, so the mark must not move: %d", m.NoticeMark)
	}
}

func TestCallerOutsideAPaneGetsNothing(t *testing.T) {
	r := newRig(t)
	r.send("s", "b")
	r.be.SetSelf(backend.PaneRef{})
	r.be.SetSelfErr(errors.New("down"))
	if _, err := r.h.Run(ctx, "claude", "PostToolUse", nil); err == nil {
		t.Fatal("a server that cannot be asked is reported to the caller, which still exits 0")
	}
}

func TestPayloadIsDrainedAndTheTimeoutHolds(t *testing.T) {
	r := newRig(t)
	pr, pw := io.Pipe()
	c, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	// A stdin the harness never closes must not hold the hook past its timeout.
	if _, err := r.h.Run(c, "claude", "PostToolUse", pr); err == nil {
		t.Fatal("expected the timeout")
	}
	_ = pw.Close()
}

// slowMarks moves the notice mark in the gap between the hook's read and its
// update, as a wake typed at that moment would.
type slowMarks struct {
	*memory.Marks
	between func()
}

func (s slowMarks) Get(c context.Context, p backend.PaneRef) (core.Marks, error) {
	m, err := s.Marks.Get(c, p)
	if s.between != nil {
		s.between()
	}
	return m, err
}

func TestAWakeTypedBetweenTheHooksReadAndUpdateIsNotAnnouncedTwice(t *testing.T) {
	r := newRig(t)
	r.send("s", "b")
	r.h.Marks = slowMarks{r.marks, func() {
		_ = r.marks.Update(ctx, me, func(m core.Marks) (core.Marks, error) { m.NoticeMark = 1; return m, nil })
	}}
	if out := r.run("claude", "PostToolUse"); out != "" {
		t.Fatalf("the wake announced it first: %s", out)
	}
}

func TestPayloadReadIsBoundedByTheConfiguredLimit(t *testing.T) {
	r := newRig(t)
	r.h.PayloadBytes = 10
	in := strings.NewReader(strings.Repeat("x", 1000))
	if _, err := r.h.Run(ctx, "claude", "PostToolUse", in); err != nil {
		t.Fatal(err)
	}
	if left := in.Len(); left != 990 {
		t.Fatalf("read %d bytes, limit 10", 1000-left)
	}
}

func (r *rig) marksNow() core.Marks {
	m, err := r.marks.Get(ctx, me)
	if err != nil {
		panic(err)
	}
	return m
}

func TestTurnEndEventStampsTurnEndedAndPrintsNothing(t *testing.T) {
	for harness, event := range map[string]string{"claude": "Stop", "codex": "Stop", "omp": "agent_end"} {
		r := newRig(t)
		r.send("orch", "body")
		r.clock.Advance(time.Second)
		if out := r.run(harness, event); out != "" {
			t.Errorf("%s %s printed %q", harness, event, out)
		}
		if m := r.marksNow(); !m.TurnEnded() || !m.TurnEndedAt.Equal(t0.Add(time.Second)) {
			t.Errorf("%s %s: marks %+v, want turn ended at t0+1s", harness, event, m)
		}
	}
}

func TestOtherEventsStartTheNextTurnOnlyWhileMarkedEnded(t *testing.T) {
	r := newRig(t)
	r.run("claude", "PostToolUse")
	if m := r.marksNow(); !m.TurnStartedAt.IsZero() {
		t.Fatalf("a call outside an ended turn wrote %+v", m)
	}
	r.clock.Advance(time.Second)
	r.run("claude", "Stop")
	r.clock.Advance(time.Second)
	r.run("claude", "UserPromptSubmit")
	m := r.marksNow()
	if m.TurnEnded() || !m.TurnStartedAt.Equal(t0.Add(2*time.Second)) {
		t.Fatalf("marks %+v, want the turn started at t0+2s", m)
	}
	r.clock.Advance(time.Second)
	r.run("claude", "PostToolUse")
	if got := r.marksNow().TurnStartedAt; !got.Equal(t0.Add(2 * time.Second)) {
		t.Fatalf("a second event moved TurnStartedAt to %v", got)
	}
}

func TestHarnessWithoutTurnEndEventsIsNeverMarked(t *testing.T) {
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Hooks.TurnEnd = nil
	cfg.Agents["claude"] = c
	r := newRigWith(t, cfg)
	for _, ev := range []string{"Stop", "agent_end", "UserPromptSubmit"} {
		r.run("claude", ev)
	}
	if m := r.marksNow(); !m.TurnEndedAt.IsZero() {
		t.Fatalf("claude configured with no turn-end event but %+v", m)
	}
}

func TestTurnEndForUnknownHarnessIsANoOp(t *testing.T) {
	r := newRig(t)
	r.run("nonesuch", "Stop")
	if m := r.marksNow(); !m.TurnEndedAt.IsZero() {
		t.Fatalf("unknown harness stamped %+v", m)
	}
}

func TestTurnStartIsNeverEarlierThanTheEndEvenIfTheClockStepsBack(t *testing.T) {
	r := newRig(t)
	end := t0.Add(time.Hour) // stamped by a clock that was ahead
	if err := r.marks.Update(ctx, me, func(m core.Marks) (core.Marks, error) { m.TurnEndedAt = end; return m, nil }); err != nil {
		t.Fatal(err)
	}
	r.run("claude", "UserPromptSubmit")
	if m := r.marksNow(); m.TurnEnded() || !m.TurnStartedAt.After(end) {
		t.Fatalf("marks %+v: the turn must read as started", m)
	}
}

func TestTheNoticeShowsASenderOnAnotherMachineByItsNameHereNow(t *testing.T) {
	r := newRig(t)
	var asked []string
	r.h.Names = func(_ context.Context, ids []string) map[string]string {
		asked = append(asked, ids...)
		return map[string]string{"h-b": "studio"}
	}
	far := backend.PaneRef{Host: "work", Pane: "block:far"}
	if _, err := r.mail.Send(ctx, me, store.Message{From: store.Sender{Pane: far, Label: "orch", HostID: "h-b"}, SentAt: t0}); err != nil {
		t.Fatal(err)
	}
	r.send("s", "b")
	if out := r.run("claude", "PostToolUse"); !strings.Contains(out, "from orch@studio, orch") {
		t.Fatalf("%s", out)
	}
	if len(asked) != 1 || asked[0] != "h-b" {
		t.Fatalf("asked %v", asked)
	}
}
