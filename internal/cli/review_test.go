package cli_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// flakyWriter fails its failAt-th write once, then writes normally.
type flakyWriter struct {
	b      strings.Builder
	n      int
	failAt int
}

func (f *flakyWriter) Write(p []byte) (int, error) {
	f.n++
	if f.n == f.failAt {
		return 0, errors.New("broken pipe")
	}
	return f.b.Write(p)
}

func TestAWriteThatFailsMidBodyLeavesTheMessagesUnread(t *testing.T) {
	r := newRig(t)
	r.wired()
	worker := backend.PaneRef{Host: "local", Session: sess, Pane: "block:aaaa1111"}
	if _, err := r.mail.Send(bg, self, store.Message{From: store.Sender{Pane: worker, Label: "w"}, Subject: "s", Body: "one\ntwo\nthree", SentAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	// Writes 1-4 are the header lines; 6 is the second body line.
	r.w = &flakyWriter{failAt: 6}
	if res := r.run("read-agent-messages", "--unread"); res.err == nil {
		t.Fatalf("a failed write was reported as success: %q", res.out)
	}
	if left, _ := r.mail.Unread(bg, self); len(left) != 1 {
		t.Fatalf("marked read without being shown: %v", left)
	}
	r.w = &flakyWriter{}
	if res := r.run("read-agent-messages", "--unread"); res.err != nil || !strings.Contains(r.w.(*flakyWriter).b.String(), "│ three") {
		t.Fatalf("%v", res.err)
	}
	if left, _ := r.mail.Unread(bg, self); len(left) != 0 {
		t.Fatalf("still unread after a full print: %v", left)
	}
}

func TestWaitForRefusesATimeoutItCannotHonour(t *testing.T) {
	r := newRig(t)
	r.pane("aaaa1111", "worker", rec("claude-code", "working"), screenFile(t, "claude_ready.vt"))
	res := r.run("wait-for", "agent-state", "-w", "worker", "--until", "done", "--timeout", "-1")
	if exitCode(res.err) != cli.ExitFailed || !strings.Contains(res.err.Error(), "out of range") {
		t.Errorf("%v", res.err)
	}
}

// blockedStatus never answers until its context ends, as a hung Rex would.
type blockedStatus struct{ *scripted }

func (b blockedStatus) Status(c context.Context, _ backend.PaneRef) (*backend.StatusRecord, error) {
	<-c.Done()
	return nil, c.Err()
}

// drive runs one command line and moves the fake clock by exactly step each
// time a timer is pending, so a sleep that is longer than it should be shows.
func (r *rig) drive(step time.Duration, args ...string) result {
	r.t.Helper()
	root := cli.NewRoot(func() (cli.Deps, error) { return r.deps, nil }, "")
	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(context.Background()) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-done:
			return result{out.String(), err}
		default:
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("%v did not finish", args)
		}
		if r.clock.Pending() > 0 {
			r.clock.Advance(step)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWaitForTimesOutInsideOnePollInterval(t *testing.T) {
	r := newRig(t)
	r.pane("aaaa1111", "worker", rec("claude-code", "working"), screenFile(t, "claude_ready.vt"))
	timeout := r.cfg.Timing.Poll.Std() / 5
	start := r.clock.Now()
	res := r.drive(timeout, "wait-for", "agent-state", "-w", "worker", "--until", "done", "--timeout", "50")
	if exitCode(res.err) != cli.ExitTimeout {
		t.Fatalf("%v", res.err)
	}
	if over := r.clock.Now().Sub(start); over > 2*timeout {
		t.Fatalf("waited %v for a %v timeout", over, timeout)
	}
}

func TestWaitForStopsAHungInspectionAtTheDeadline(t *testing.T) {
	r := newRig(t)
	r.pane("aaaa1111", "worker", rec("claude-code", "working"), screenFile(t, "claude_ready.vt"))
	r.deps.Backend = blockedStatus{r.be}
	res := r.drive(time.Second, "wait-for", "agent-state", "-w", "worker", "--until", "done", "--timeout", "2000")
	if exitCode(res.err) != cli.ExitTimeout {
		t.Fatalf("%v", res.err)
	}
	if !strings.Contains(res.err.Error(), "before the pane answered") {
		t.Fatalf("%v", res.err)
	}
}
