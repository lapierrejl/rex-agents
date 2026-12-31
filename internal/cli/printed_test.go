package cli_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// hostile is text that would retitle the terminal, reverse the line and
// start a line of its own.
const hostile = "x\x1b]0;t\x07\u202e\nFORGED"

func assertInert(t *testing.T, out string) {
	t.Helper()
	if strings.ContainsAny(out, "\x1b\x07\u202e") || strings.Contains("\n"+out, "\nFORGED") {
		t.Fatalf("printed raw: %q", out)
	}
	if !strings.Contains(out, "FORGED") {
		t.Fatalf("the text was not printed: %q", out)
	}
}

func TestListAgentsPrintsUntrustedCellsInert(t *testing.T) {
	for name, set := range map[string]func(*rig){
		"label": func(r *rig) { r.pane("aaaa1111", hostile, rec("claude-code", "idle"), backend.Screen{}) },
		"state": func(r *rig) { r.pane("aaaa1111", "w", rec("claude-code", hostile), backend.Screen{}) },
		"tab": func(r *rig) {
			ref := r.pane("aaaa1111", "w", rec("claude-code", "idle"), backend.Screen{})
			r.be.SetPlace(ref, "work", "window:w", hostile, "/w")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			set(r)
			res := r.run("list-agents")
			if res.err != nil {
				t.Fatal(res.err)
			}
			assertInert(t, res.out)
		})
	}
}

type failing struct{ *fake.Fake }

func (failing) Snapshot(context.Context, string) (backend.Snapshot, error) {
	return backend.Snapshot{}, errors.New(hostile)
}

func TestUnreachableMachineErrorIsPrintedInert(t *testing.T) {
	r, errw := listRig(t)
	r.deps.Servers = serverMap{"unix:///mac": failing{fake.New()}, "unix:///desk": failing{fake.New()}}
	if res := r.run("list-agents", "--all-hosts"); res.err != nil {
		t.Fatal(res.err)
	}
	assertInert(t, errw.String())
}

func TestReportedErrorIsPrintedInert(t *testing.T) {
	var stderr bytes.Buffer
	cli.Report(errors.New("rex ls: x\x1b[2J\u202e\nFORGED line"), &stderr)
	if got, want := stderr.String(), "rex-agents: rex ls: x [2J \nFORGED line\n"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

func TestPeekPromptPrintsUntrustedTextInert(t *testing.T) {
	r, _ := permissionRig(t)
	screen := dialogScreen(t, "claude_permission.vt")
	for i, l := range screen.Lines {
		if strings.Contains(l.String(), "4. No") {
			screen.Lines[i] = append(l, rex.ParseVT("\u202eFORGED").Lines[0]...)
		}
	}
	b := &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: hostile, Msg: hostile, OwnerPID: 7}
	r.pane("aaaa1111", "worker", b, screen)
	res := r.run("peek-prompt", "-w", "worker")
	if res.err != nil {
		t.Fatal(res.err)
	}
	assertInert(t, res.out)
	// The record, the screen line and the parsed option each carry the text.
	for _, want := range []string{"blocked: x ]0;t", "  4. No FORGED"} {
		if !strings.Contains(res.out, want) {
			t.Fatalf("no %q in %q", want, res.out)
		}
	}
	id := decode(t, r.run("peek-prompt", "-w", "worker", "--json").out)["prompt"].(map[string]any)["id"].(string)
	res = r.run("respond", "-w", "worker", "4", "--prompt", id)
	if res.err != nil {
		t.Fatal(res.err)
	}
	assertInert(t, res.out)
}

func TestNotWaitingStateIsPrintedInert(t *testing.T) {
	r := newRig(t)
	r.pane("aaaa1111", "worker", rec("claude-code", hostile), backend.Screen{})
	res := r.run("peek-prompt", "-w", "worker")
	if res.err != nil {
		t.Fatal(res.err)
	}
	assertInert(t, res.out)
}

func TestCapturePanePrintsFormatCharactersInert(t *testing.T) {
	r := newRig(t)
	r.pane("aaaa1111", "worker", rec("claude-code", "idle"), rex.ParseVT("one\u202e\ntwo\n"))
	res := r.run("capture-pane", "-w", "worker")
	if res.err != nil || res.out != "one \ntwo\n" {
		t.Fatalf("%v %q", res.err, res.out)
	}
}

func TestSessionLabelsOfAnotherMachineArePrintedInert(t *testing.T) {
	r, _ := newRemoteRig(t)
	far := fake.New()
	far.AddSession(backend.Session{ID: "session:m1", Label: hostile})
	r.deps.Servers = serverMap{"mac.example.ts.net": far}
	res := r.run("start-agent", "claude", "--name", "CE-1", "--cwd", "/w", "--host", "mac")
	if res.err == nil {
		t.Fatal(res.out)
	}
	var stderr bytes.Buffer
	cli.Report(res.err, &stderr)
	assertInert(t, stderr.String())
}

func TestForwardedReplyIsPrintedInertAndJSONUntouched(t *testing.T) {
	reply := remote.Reply{Stdout: "a\tb\x1b\u202e\nFORGED\n", Stderr: "warn\x1b\nFORGED\n"}
	for _, tc := range []struct {
		args        []string
		out, stderr string
	}{
		{[]string{"queue", "ls", "--host", "mac"}, "a\tb  \nFORGED\n", "warn \nFORGED\n"},
		{[]string{"queue", "ls", "--host", "mac", "--json"}, reply.Stdout, "warn \nFORGED\n"},
	} {
		r, p := newRemoteRig(t)
		p.Answer = func(remote.Call) (remote.Reply, error) { return reply, nil }
		var errw bytes.Buffer
		r.errw = &errw
		res := r.run(tc.args...)
		if res.err != nil || res.out != tc.out || errw.String() != tc.stderr {
			t.Fatalf("%v: %v %q %q", tc.args, res.err, res.out, errw.String())
		}
	}
}

func TestNoReplyFromAnotherMachineIsPrintedOnOneLine(t *testing.T) {
	r, p := newRemoteRig(t)
	p.Answer = func(remote.Call) (remote.Reply, error) {
		return remote.Reply{}, &remote.NoReplyError{Host: "mac", Status: 1, Stderr: hostile}
	}
	res := r.run("queue", "rm", "q-1", "--host", "mac")
	if res.err == nil {
		t.Fatal(res.out)
	}
	var stderr bytes.Buffer
	cli.Report(res.err, &stderr)
	assertInert(t, stderr.String())
}

func TestQueuedLineFromAnotherMachineIsPrintedInert(t *testing.T) {
	r, p := newRemoteRig(t)
	p.Answer = func(c remote.Call) (remote.Reply, error) {
		if c.Argv[0] == "queue" {
			return remote.Reply{Stdout: `{"id":"q-1","pane":"x\u001b\u202e\nFORGED"}`}, nil
		}
		return remote.Reply{Stdout: "idle\n"}, nil
	}
	res := r.run("queue", "-w", "worker@mac", "--wait", "go")
	if res.err != nil {
		t.Fatal(res.err)
	}
	assertInert(t, res.out)
}

func TestOutboxLsPrintsTheHostInert(t *testing.T) {
	r, _ := newRemoteRig(t)
	m := store.HeldMail{ID: "m-1", For: store.ForName("mac"), Host: hostile, Target: "worker", HeldAt: r.clock.Now()}
	if err := r.outbox.Hold(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	res := r.run("outbox", "ls")
	if res.err != nil {
		t.Fatal(res.err)
	}
	assertInert(t, res.out)
}

func TestDoctorPrintsAnotherMachinesErrorInert(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"b"}, NoAnswer: map[string]error{"b": errors.New(hostile)},
		IDs: map[string]backend.ServerID{"": {Host: "h-here", Instance: "i0"}}}
	d := doctorWith(t, fake.New(), peer, "here", sameWatcher)
	peer.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, errors.New(hostile) }
	out, _, _ := runDoctor(d)
	assertInert(t, out)
}

func TestErrorsThatQuoteAPanesStateArePrintedOnOneLine(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		says string
	}{
		"wait-for timeout":  {[]string{"wait-for", "agent-state", "-w", "worker", "--until", "idle", "--timeout", "1000"}, "timed out; the pane is"},
		"interrupt refusal": {[]string{"interrupt", "-w", "worker"}, "the agent is not working"},
		"respond refusal":   {[]string{"respond", "-w", "worker", "1", "--prompt", "p"}, "the agent is not waiting"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.pane("aaaa1111", "worker", rec("claude-code", hostile), backend.Screen{})
			res := r.run(tc.args...)
			var stderr bytes.Buffer
			cli.Report(res.err, &stderr)
			if !strings.Contains(stderr.String(), tc.says) {
				t.Fatalf("no %q in %q", tc.says, stderr.String())
			}
			assertInert(t, stderr.String())
		})
	}
}
