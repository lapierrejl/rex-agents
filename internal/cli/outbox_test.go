package cli_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

var errMacDown = &remote.UnreachableError{Err: &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "connection refused"}}

// held is the mail held for the machine addressed as host, by name or by
// its host id.
func (r *rig) held(host string) []store.HeldMail {
	r.t.Helper()
	all, err := r.outbox.Held(bg)
	if err != nil {
		r.t.Fatal(err)
	}
	out := slices.Clone(all[store.ForName(host)])
	for f, ms := range all {
		if _, ok := f.ID(); ok {
			out = append(out, slices.DeleteFunc(slices.Clone(ms), func(m store.HeldMail) bool { return m.Host != host })...)
		}
	}
	return out
}

func (r *rig) countWatcherStarts() *int {
	n := new(int)
	r.deps.EnsureWatcher = func(context.Context, io.Writer) { *n++ }
	return n
}

func TestRemoteMailIsHeldWhenTheCallReachesNothingOrIsLost(t *testing.T) {
	for name, tc := range map[string]struct {
		err     error
		unknown bool
	}{
		"unreachable": {errMacDown, false},
		"unknown":     {remote.ErrUnknownOutcome, true},
	} {
		t.Run(name, func(t *testing.T) {
			r, p := newRemoteRig(t)
			started := r.countWatcherStarts()
			p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, tc.err }
			res := r.run("send-agent-message", "-w", "worker@mac", "--subject", "DONE", "the body")
			if res.err != nil {
				t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
			}
			want := fmt.Sprintf("held for mac: %s; retrying until 2026-12-10T12:00:00Z; the background service sends it, after an upgrade only once rex-agents service restart has run\n", tc.err)
			if res.out != want {
				t.Fatalf("out %q, want %q", res.out, want)
			}
			if *started != 1 {
				t.Fatalf("watcher started %d times", *started)
			}
			held := r.held("mac")
			if len(held) != 1 {
				t.Fatalf("held %+v", held)
			}
			m := held[0]
			call := p.Calls()[0]
			if m.ID != call.From.MessageID || m.Target != "worker" || m.Subject != "DONE" || m.Body != "the body" ||
				m.Attempts != 1 || m.Unknown != tc.unknown || m.From.Pane != self.Pane || m.From.Label != "orch" {
				t.Fatalf("held %+v for call %+v", m, call)
			}
		})
	}
}

func TestRemoteMailIsNotHeldWhenAnswered(t *testing.T) {
	for name, tc := range map[string]struct {
		reply remote.Reply
		err   error
		code  int
	}{
		"delivered":  {remote.Reply{Stdout: "sent #1 to w\n"}, nil, 0},
		"refused":    {remote.Reply{Exit: 1, Stderr: "rex-agents: undeliverable\n"}, nil, 1},
		"no reply":   {remote.Reply{}, &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "unknown command"}, 1},
		"no program": {remote.Reply{}, remote.ErrNoProgram, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r, p := newRemoteRig(t)
			p.Answer = func(remote.Call) (remote.Reply, error) { return tc.reply, tc.err }
			res := r.run("send-agent-message", "-w", "worker@mac", "--subject", "s", "b")
			if exitCode(res.err) != tc.code || strings.Contains(res.out, "held") {
				t.Fatalf("exit %d: %v %q", exitCode(res.err), res.err, res.out)
			}
			if n := len(p.Calls()); n != 1 {
				t.Fatalf("%d calls", n)
			}
			if h := r.held("mac"); len(h) != 0 {
				t.Fatalf("held %+v", h)
			}
		})
	}
}

func TestRemoteMailWaitsBehindMailAlreadyHeld(t *testing.T) {
	r, p := newRemoteRig(t)
	if err := r.outbox.Hold(bg, store.HeldMail{ID: "first", For: store.ForName("mac"), Host: "mac", Target: "worker", HeldAt: r.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	res := r.run("send-agent-message", "-w", "worker@mac", "--subject", "second", "b")
	if res.err != nil || !strings.HasPrefix(res.out, "held for mac: earlier mail for it is held under its name;") {
		t.Fatalf("%v %q", res.err, res.out)
	}
	if n := len(p.Calls()); n != 0 {
		t.Fatalf("%d direct calls", n)
	}
	if h := r.held("mac"); len(h) != 2 || h[0].ID != "first" || h[1].Subject != "second" || h[1].Attempts != 0 {
		t.Fatalf("held %+v", h)
	}
}

func TestRemoteMailFailsWhenTheOutboxIsFull(t *testing.T) {
	r, p := newRemoteRig(t)
	for i := range r.cfg.Limits.OutboxMessages {
		if err := r.outbox.Hold(bg, store.HeldMail{ID: fmt.Sprint(i), For: store.ForName("mac"), Host: "mac", HeldAt: r.clock.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	res := r.run("send-agent-message", "-w", "worker@mac", "--subject", "s", "b")
	if exitCode(res.err) != cli.ExitFailed || !strings.Contains(res.err.Error(), "cannot hold mail for mac: the outbox is full: 100 messages are held") {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
	if n := len(p.Calls()); n != 0 {
		t.Fatalf("%d calls", n)
	}
}

func TestRemoteMailOverTheLimitsIsRefusedBeforeAnyCall(t *testing.T) {
	r, p := newRemoteRig(t)
	p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, errMacDown }
	res := r.run("send-agent-message", "-w", "worker@mac", "--subject", strings.Repeat("s", r.cfg.Limits.MailSubjectBytes+1), "b")
	if exitCode(res.err) != cli.ExitFailed || !strings.Contains(res.err.Error(), "subject") {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
	if n, h := len(p.Calls()), r.held("mac"); n != 0 || len(h) != 0 {
		t.Fatalf("%d calls, held %+v", n, h)
	}
}

func TestOutboxLs(t *testing.T) {
	r, p := newRemoteRig(t)
	if res := r.run("outbox", "ls"); res.err != nil || res.out != "nothing held\n" {
		t.Fatalf("%v %q", res.err, res.out)
	}
	if res := r.run("outbox", "ls", "--json"); res.err != nil || res.out != "{\n  \"messages\": []\n}\n" {
		t.Fatalf("%v %q", res.err, res.out)
	}
	t0 := r.clock.Now()
	for _, m := range []store.HeldMail{
		{ID: "m-pc", For: store.ForName("pc"), Host: "pc", Target: "w2", Subject: "to pc", HeldAt: t0},
		{ID: "m-mac2", For: store.ForID("h-mac"), Host: "mac", Target: "worker", Subject: "second", HeldAt: t0.Add(-time.Minute)},
		{ID: "m-mac1", For: store.ForName("mac"), Host: "mac", Target: "worker", Subject: "first", HeldAt: t0.Add(-2 * time.Hour), Attempts: 3, LastTry: t0, LastError: "no reply from mac: rex exited 1: refused"},
	} {
		if err := r.outbox.Hold(bg, m); err != nil {
			t.Fatal(err)
		}
	}
	res := r.run("outbox", "ls")
	want := "" +
		"HOST  HOST ID  ID      TARGET  HELD  ATTEMPTS  SUBJECT  LAST ERROR\n" +
		"mac   -        m-mac1  worker  2h    3         first    no reply from mac: rex exited 1: refused\n" +
		"mac   h-mac    m-mac2  worker  1m    0         second   \n" +
		"pc    -        m-pc    w2      0s    0         to pc    \n"
	if res.err != nil || res.out != want {
		t.Fatalf("%v\n%s\nwant\n%s", res.err, res.out, want)
	}
	res = r.run("outbox", "ls", "--json")
	var got struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal([]byte(res.out), &got); err != nil || len(got.Messages) != 3 {
		t.Fatalf("%v %s", err, res.out)
	}
	first := got.Messages[0]
	if first["host"] != "mac" || first["id"] != "m-mac1" || first["target"] != "worker" || first["subject"] != "first" ||
		first["held_at"] != "2026-12-07T10:00:00Z" || first["attempts"] != 3.0 || first["last_try"] != "2026-12-07T12:00:00Z" ||
		first["last_error"] != "no reply from mac: rex exited 1: refused" {
		t.Fatalf("%v", first)
	}
	if _, ok := first["host_id"]; ok || got.Messages[1]["host_id"] != "h-mac" {
		t.Fatalf("host ids %v, %v", first["host_id"], got.Messages[1]["host_id"])
	}
	if _, ok := got.Messages[1]["last_try"]; ok {
		t.Fatalf("a message never tried has a last_try: %v", got.Messages[1])
	}
	if n := len(p.Calls()); n != 0 {
		t.Fatalf("outbox ls made %d calls", n)
	}
}

func TestALostReplyThatCannotBeHeldSaysTheMessageMayHaveArrived(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		code int
		msg  string
	}{
		"unknown":     {remote.ErrUnknownOutcome, cli.ExitUnknown, "no reply from mac; the message may have been delivered, and was not held: the outbox is full"},
		"unreachable": {errMacDown, cli.ExitFailed, "cannot hold mail for mac: the outbox is full"},
	} {
		t.Run(name, func(t *testing.T) {
			r, p := newRemoteRig(t)
			for i := range r.cfg.Limits.OutboxMessages {
				if err := r.outbox.Hold(bg, store.HeldMail{ID: fmt.Sprint(i), For: store.ForID("h-pc"), Host: "pc", HeldAt: r.clock.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, tc.err }
			res := r.run("send-agent-message", "-w", "worker@mac", "--subject", "s", "b")
			if exitCode(res.err) != tc.code || !strings.HasPrefix(res.err.Error(), tc.msg) {
				t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
			}
			if n := len(p.Calls()); n != 1 {
				t.Fatalf("%d calls", n)
			}
		})
	}
}

func TestMailToALabelNamedMachineIsHeldThenDelivered(t *testing.T) {
	r, p := newRemoteRig(t)
	p.HostLabels = []string{"Studio"}
	p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, errMacDown }
	res := r.run("send-agent-message", "-w", "worker@studio", "--subject", "s", "b")
	if res.err != nil || !strings.HasPrefix(res.out, "held for Studio:") {
		t.Fatalf("%v %q", res.err, res.out)
	}
	p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{Stdout: "sent #1 to worker\n"}, nil }
	h := r.held("Studio")
	if len(h) != 1 {
		t.Fatalf("held %+v", h)
	}
	round, err := r.deps.Outbox.Round(bg, h[0].For)
	if round != (outbox.RoundResult{Left: 0, Outcome: outbox.Answered}) || err != nil {
		t.Fatalf("round: %+v, %v", round, err)
	}
	calls := p.Calls()
	if len(calls) != 2 || calls[1].To.Server != "Studio" || calls[1].From.MessageID != calls[0].From.MessageID {
		t.Fatalf("calls %+v, want the held message sent again to Studio", calls)
	}
	if h := r.held("Studio"); len(h) != 0 {
		t.Fatalf("still held %+v", h)
	}
}
