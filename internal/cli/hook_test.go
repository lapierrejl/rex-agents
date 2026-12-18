package cli_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/store"
)

func TestHookPrintsTheNoticeAndExitsZero(t *testing.T) {
	r := newRig(t)
	r.wired()
	r.deps.Mail.Send(bg, self, store.Message{From: store.Sender{Pane: backend.PaneRef{Host: "local", Pane: "block:aaaa1111"}, Label: "worker"}, Subject: "s", Body: "b", SentAt: r.clock.Now()})
	t.Setenv("REX_BLOCK", string(self.Pane))
	r.stdin = `{"hook_event_name":"PostToolUse"}`
	res := r.run("hook", "claude", "PostToolUse")
	if res.err != nil || !strings.Contains(res.out, "You have 1 unread message from worker") || !strings.Contains(res.out, "additionalContext") {
		t.Fatalf("%v %s", res.err, res.out)
	}
	if res := r.run("hook", "claude", "PostToolUse"); res.err != nil || res.out != "" {
		t.Fatalf("once: %v %q", res.err, res.out)
	}
}

func TestHookDoesNothingWithoutRexBlock(t *testing.T) {
	r := newRig(t)
	r.wired()
	r.deps.Mail.Send(bg, self, store.Message{From: store.Sender{Label: "worker"}, SentAt: r.clock.Now()})
	t.Setenv("REX_BLOCK", "")
	if res := r.run("hook", "claude", "PostToolUse"); res.err != nil || res.out != "" {
		t.Fatalf("%v %q", res.err, res.out)
	}
	if m, _ := r.deps.Marks.Get(bg, self); m.NoticeMark != 0 {
		t.Fatal("nothing was announced")
	}
}

func TestHookExitsZeroOnEveryFailure(t *testing.T) {
	t.Setenv("REX_BLOCK", "block:x")
	r := newRig(t)
	r.wired()
	r.be.SetSelfErr(errors.New("connection refused"))
	r.stdin = "not json at all \x00\xff"
	if res := r.run("hook", "claude", "PostToolUse"); res.err != nil {
		t.Fatalf("a failing hook must not fail the harness: %v", res.err)
	}
	r2 := newRig(t) // stores not wired
	if res := r2.run("hook", "claude", "PostToolUse"); res.err != nil {
		t.Fatal(res.err)
	}
}

func TestHookExitsZeroOnBadArguments(t *testing.T) {
	t.Setenv("REX_BLOCK", "block:x")
	r := newRig(t)
	r.wired()
	for _, args := range [][]string{
		{"hook"}, {"hook", "claude"}, {"hook", "--bogus", "claude", "PostToolUse"}, {"hook", "claude", "PostToolUse", "extra", "-x"},
	} {
		if res := r.run(args...); res.err != nil || res.out != "" {
			t.Errorf("%v: err %v out %q", args, res.err, res.out)
		}
	}
}
