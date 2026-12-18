package cli_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// recPeer records the deadline of each call; with block set it answers only
// when the caller's deadline passes.
type recPeer struct {
	remote.Fake
	deadlines []time.Duration // 0 = no deadline
	block     bool
}

func (p *recPeer) Call(ctx context.Context, to remote.Dest, from remote.Origin, argv []string) (remote.Reply, error) {
	left := time.Duration(0)
	if dl, ok := ctx.Deadline(); ok {
		left = time.Until(dl)
	}
	p.deadlines = append(p.deadlines, left)
	if p.block {
		<-ctx.Done()
		return remote.Reply{}, ctx.Err()
	}
	return p.Fake.Call(ctx, to, from, argv)
}

// selfOnly is a backend that answers only who the caller is and lists panes
// for its label; any other call panics, so a remote command that touched the local backend fails the test.
type selfOnly struct {
	backend.Backend
	be backend.Backend
}

func (s selfOnly) Self(ctx context.Context) (backend.PaneRef, bool, error) { return s.be.Self(ctx) }
func (s selfOnly) ListPanes(ctx context.Context) ([]backend.PaneInfo, error) {
	return s.be.ListPanes(ctx)
}

// untouched stores panic on any call.
type untouchedQueue struct{ store.QueueStore }
type untouchedMail struct{ store.MailStore }

func newRemoteRig(t *testing.T) (*rig, *recPeer) {
	r := newRig(t)
	r.cfg.Host.Name = "linux"
	r.cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
	p := &recPeer{}
	p.IDs = map[string]backend.ServerID{"": {Host: "h-linux", Instance: "i-linux"}, "mac.example.ts.net": {Host: "h-mac", Instance: "i-mac"}}
	r.deps.Config, r.deps.Peer = r.cfg, p
	r.deps.Backend = selfOnly{be: r.be}
	far := fake.New()
	far.AddSession(backend.Session{ID: "session:m1", Label: "work"})
	far.AddSession(backend.Session{ID: "session:m2", Label: "agents"})
	r.deps.Servers = serverMap{"mac.example.ts.net": far}
	r.deps.Queue, r.deps.Mail = untouchedQueue{}, untouchedMail{}
	r.outbox = memory.NewOutbox(r.cfg.Rules())
	ob := outbox.FromConfig(r.cfg)
	ob.Store, ob.Peer, ob.Machines, ob.Clock = r.outbox, p, remote.Directory{Config: r.cfg, Hosts: p, Routes: &r.routes}, r.clock
	ob.Mail, ob.Backend, ob.Audit = r.mail, r.be, func(context.Context, outbox.Event) {}
	r.deps.Outbox = &ob
	return r, p
}

func TestRemoteCommandsForwardTheirCommandLine(t *testing.T) {
	const remoteTimeout, startTimeout = 20 * time.Second, 120 * time.Second
	for _, tc := range []struct {
		args     []string
		argv     []string
		deadline time.Duration
	}{
		{[]string{"send-agent-message", "-w", "worker@mac", "--subject", "hi", "the body"},
			[]string{"send-agent-message", "--subject=hi", "--window=worker", "the body"}, remoteTimeout},
		{[]string{"queue", "-w", "worker@mac", "--", "ls"},
			[]string{"queue", "--window=worker", "--", "ls"}, remoteTimeout},
		{[]string{"queue", "ls", "--host", "mac", "--json"},
			[]string{"queue", "ls", "--json=true"}, remoteTimeout},
		{[]string{"queue", "ls", "-w", "worker@mac"},
			[]string{"queue", "ls", "--window=worker"}, remoteTimeout},
		{[]string{"queue", "rm", "q-1", "--host", "mac"},
			[]string{"queue", "rm", "q-1"}, remoteTimeout},
		{[]string{"start-agent", "claude", "--name", "CE-1", "--cwd", "/w", "--session", "S", "--host", "mac", "--", "--model", "x"},
			[]string{"start-agent", "--cwd=/w", "--name=CE-1", "--session=S", "claude", "--", "--model", "x"}, remoteTimeout + startTimeout},
		{[]string{"start-agent", "claude", "--name", "CE-1", "--cwd", "/w", "--session", "S", "--host", "mac"},
			[]string{"start-agent", "--cwd=/w", "--name=CE-1", "--session=S", "claude"}, remoteTimeout + startTimeout},
		{[]string{"list-agents", "--host", "mac", "--all"},
			[]string{"list-agents", "--all=true"}, remoteTimeout},
		// A wait's bound runs on the fake clock, not as a context deadline:
		// TestRemoteWaitSlices covers it.
		{[]string{"wait-for", "agent-state", "-w", "worker@mac", "--until", "idle", "--timeout", "5000"},
			[]string{"wait-for", "agent-state", "--timeout=5000", "--until=idle", "--window=worker"}, 0},
		{[]string{"wait-for", "agent-state", "-w", "worker@mac", "--until", "idle"},
			[]string{"wait-for", "agent-state", "--until=idle", "--window=worker", "--timeout=60000"}, 0},
		{[]string{"peek-prompt", "-w", "worker@mac", "--json"},
			[]string{"peek-prompt", "--json=true", "--window=worker"}, remoteTimeout},
		{[]string{"peek-input", "-w", "worker@mac"},
			[]string{"peek-input", "--window=worker"}, remoteTimeout},
		{[]string{"capture-pane", "-w", "worker@mac", "--lines", "5"},
			[]string{"capture-pane", "--lines=5", "--window=worker"}, remoteTimeout},
		{[]string{"respond", "-w", "worker@mac", "2", "--prompt", "p1"},
			[]string{"respond", "--prompt=p1", "--window=worker", "2"}, remoteTimeout},
		{[]string{"close-window", "-w", "worker@mac"},
			[]string{"close-window", "--window=worker"}, remoteTimeout},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			r, p := newRemoteRig(t)
			p.Answer = func(remote.Call) (remote.Reply, error) {
				return remote.Reply{Exit: 3, Stdout: "out from mac\n", Stderr: "err from mac\n"}, nil
			}
			res := r.run(tc.args...)
			if exitCode(res.err) != 3 || res.out != "out from mac\nerr from mac\n" {
				t.Fatalf("exit %d, out %q", exitCode(res.err), res.out)
			}
			calls := p.Calls()
			if len(calls) != 1 {
				t.Fatalf("%d calls", len(calls))
			}
			c := calls[0]
			if !reflect.DeepEqual(c.Argv, tc.argv) {
				t.Fatalf("argv %q, want %q", c.Argv, tc.argv)
			}
			if c.To.Name != "mac" || c.To.Server != "mac.example.ts.net" {
				t.Fatalf("to %+v", c.To)
			}
			wantID := tc.args[0] == "send-agent-message"
			if c.From.Host != "linux" || c.From.Pane != self.Pane || c.From.Label != "orch" || (c.From.MessageID != "") != wantID {
				t.Fatalf("from %+v", c.From)
			}
			got := p.deadlines[0]
			if tc.deadline == 0 && got != 0 || tc.deadline != 0 && (got > tc.deadline || got < tc.deadline-5*time.Second) {
				t.Fatalf("deadline %v, want %v", got, tc.deadline)
			}
		})
	}
}

func TestRemoteReplyExitZeroAndCut(t *testing.T) {
	r, p := newRemoteRig(t)
	p.Answer = func(remote.Call) (remote.Reply, error) {
		return remote.Reply{Stdout: "partial", Truncated: true}, nil
	}
	res := r.run("capture-pane", "-w", "worker@mac")
	if res.err != nil || !strings.HasPrefix(res.out, "partial") || !strings.Contains(res.out, "was cut") {
		t.Fatalf("%v %q", res.err, res.out)
	}
}

func TestRemoteSendGivesEachMessageItsOwnID(t *testing.T) {
	r, p := newRemoteRig(t)
	for range 2 {
		if res := r.run("send-agent-message", "-w", "worker@mac", "--subject", "s", "b"); res.err != nil {
			t.Fatal(res.err)
		}
	}
	c := p.Calls()
	if c[0].From.MessageID == "" || c[0].From.MessageID == c[1].From.MessageID {
		t.Fatalf("ids %q %q", c[0].From.MessageID, c[1].From.MessageID)
	}
}

func TestRemoteOriginOutsideAPane(t *testing.T) {
	r, p := newRemoteRig(t)
	r.deps.Backend = selfOnly{be: outside{r.be}}
	if res := r.run("queue", "-w", "worker@mac", "go"); res.err != nil {
		t.Fatal(res.err)
	}
	if from := p.Calls()[0].From; from != (remote.Origin{Host: "linux"}) {
		t.Fatalf("%+v", from)
	}
}

type outside struct{ backend.Backend }

func (outside) Self(context.Context) (backend.PaneRef, bool, error) {
	return backend.PaneRef{}, false, nil
}

func TestRemotePeerErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		block bool
		code  int
		msg   string
	}{
		{"no program", remote.ErrNoProgram, false, 1, "rex-agents not found on mac (hosts.mac.program)"},
		{"no reply", &remote.NoReplyError{Host: "mac", Status: 3, Stderr: "refused"}, false, 1, "no reply from mac: rex exited 3: refused"},
		{"unreachable", &remote.UnreachableError{Err: &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "connection refused"}}, false, 1, "no reply from mac: rex exited 1: connection refused"},
		{"unknown", remote.ErrUnknownOutcome, false, 4, "no reply from mac; the command may have run"},
		{"deadline", nil, true, 4, "no reply from mac; the command may have run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := newRemoteRig(t)
			r.cfg.Remote.Timeout = config.Duration(10 * time.Millisecond)
			r.deps.Config = r.cfg
			p.block = tc.block
			p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, tc.err }
			res := r.run("close-window", "-w", "worker@mac")
			if exitCode(res.err) != tc.code || res.err.Error() != tc.msg {
				t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
			}
		})
	}
}

func TestRemoteRefusals(t *testing.T) {
	for _, tc := range []struct {
		args []string
		msg  string
		cfg  func(*config.Config)
	}{
		{[]string{"read-agent-messages", "-w", "worker@mac", "--unread"}, "a mailbox is read on its own machine", nil},
		{[]string{"close-window", "-w", "@mac"}, "names no pane", nil},
		{[]string{"start-agent", "claude", "--name", "x", "--cwd", "/w", "--host", "mac"}, "start-agent on another machine needs --session, a session on mac; its sessions are: agents, work", nil},
		{[]string{"list-agents", "--host", "pc"}, "pc is not in [hosts] or in rex hosts list; add it with rex hosts add pc ENDPOINT", nil},
		{[]string{"queue", "ls", "--host", "mac", "-w", "worker@mac"}, "not both", nil},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			r, p := newRemoteRig(t)
			if tc.cfg != nil {
				tc.cfg(&r.cfg)
				r.deps.Config = r.cfg
			}
			res := r.run(tc.args...)
			if exitCode(res.err) == 0 || !strings.Contains(res.err.Error(), tc.msg) {
				t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
			}
			if n := len(p.Calls()); n != 0 {
				t.Fatalf("%d calls", n)
			}
		})
	}
}

func TestALabelFromRexsHostListIsAMachineIgnoringCase(t *testing.T) {
	for _, args := range [][]string{
		{"capture-pane", "-w", "worker@studio"},
		{"list-agents", "--host", "STUDIO"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r, p := newRemoteRig(t)
			p.HostLabels = []string{"Studio"}
			if res := r.run(args...); res.err != nil {
				t.Fatal(res.err)
			}
			calls := p.Calls()
			if len(calls) != 1 || !reflect.DeepEqual(calls[0].To, remote.Dest{Name: "Studio", Server: "Studio", Program: []string{"rex-agents"}, Asked: remote.AskedByName}) {
				t.Fatalf("calls %+v", calls)
			}
		})
	}
}

func TestHostsWinsOverALabel(t *testing.T) {
	r, p := newRemoteRig(t)
	p.HostLabels = []string{"mac"}
	if res := r.run("capture-pane", "-w", "worker@MAC"); res.err != nil {
		t.Fatal(res.err)
	}
	if calls := p.Calls(); len(calls) != 1 || calls[0].To.Server != "mac.example.ts.net" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestRexsHostListIsReadOnlyForAnUnknownSuffix(t *testing.T) {
	for _, args := range [][]string{
		{"capture-pane", "-w", "orch"},
		{"capture-pane", "-w", "orch@linux"},
		{"capture-pane", "-w", "worker@mac"},
		{"list-agents", "--host", "mac"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r, p := newRemoteRig(t)
			r.deps.Backend = r.be
			r.deps.Queue, r.deps.Mail = r.queue, r.mail
			p.LabelsErr = errors.New("must not be read")
			if res := r.run(args...); res.err != nil {
				t.Fatal(res.err)
			}
			if n := p.LabelsCalls(); n != 0 {
				t.Fatalf("Labels called %d times", n)
			}
		})
	}
}

func TestAKeyedMachineIsAskedForItsIDOnceAndThenKnown(t *testing.T) {
	for _, args := range [][]string{
		{"capture-pane", "-w", "worker@mac"},
		{"list-agents", "--host", "mac"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r, p := newRemoteRig(t)
			r.deps.Backend = r.be
			r.deps.Queue, r.deps.Mail = r.queue, r.mail
			for range 2 {
				if res := r.run(args...); res.err != nil {
					t.Fatal(res.err)
				}
			}
			asked := 0
			for _, server := range p.Identified() {
				if server == "mac.example.ts.net" {
					asked++
				}
			}
			if asked != 1 {
				t.Fatalf("mac was asked for its id %d times, want once", asked)
			}
		})
	}
}

func TestAFailedHostListFailsTheCommand(t *testing.T) {
	for _, args := range [][]string{
		{"capture-pane", "-w", "worker@studio"},
		{"list-agents", "--host", "studio"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r, p := newRemoteRig(t)
			r.deps.Backend = r.be
			r.be.AddPane(backend.PaneRef{Host: "local", Session: sess, Pane: "block:near"}, "worker@studio", 2)
			p.LabelsErr = errors.New("rex hosts list --json: exit 1: rex is down")
			res := r.run(args...)
			if exitCode(res.err) != 1 || !strings.Contains(res.err.Error(), "rex is down") || len(p.Calls()) != 0 {
				t.Fatalf("exit %d: %v; %d calls", exitCode(res.err), res.err, len(p.Calls()))
			}
			if n := strings.Count(res.err.Error(), "rex hosts list"); n != 1 {
				t.Fatalf("%q names rex hosts list %d times, want once", res.err, n)
			}
		})
	}
}

func TestWithNoHostNameACommandIsForwardedWithoutOne(t *testing.T) {
	r, p := newRemoteRig(t)
	r.cfg.Host.Name = ""
	r.deps.Config, r.deps.Backend = r.cfg, r.be
	r.deps.Queue, r.deps.Mail = r.queue, r.mail
	if res := r.run("list-agents", "--host", "mac"); res.err != nil {
		t.Fatal(res.err)
	}
	if calls := p.Calls(); len(calls) != 1 || calls[0].From.Host != "" {
		t.Fatalf("%+v", calls)
	}
}

func TestACallThisMachineCannotSignIsWordedWithItsFix(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&remote.NeedsNameError{Host: "mac"}, "mac runs an older rex-agents; set host.name here to the label mac has for this machine"},
		{remote.ErrNoIdentity, "this machine has no Rex host id (Rex has no state directory) and no host.name; set host.name"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			r, p := newRemoteRig(t)
			r.deps.Backend = r.be
			r.deps.Queue, r.deps.Mail = r.queue, r.mail
			p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, tc.err }
			res := r.run("list-agents", "--host", "mac")
			if exitCode(res.err) != 1 || res.err.Error() != tc.want {
				t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
			}
		})
	}
}

func TestNoPaneForAnUnknownHostSaysSo(t *testing.T) {
	r, p := newRemoteRig(t)
	r.deps.Backend = r.be
	res := r.run("capture-pane", "-w", "worker@pc")
	if exitCode(res.err) != 1 || !strings.Contains(res.err.Error(), "pc is not a known machine") || len(p.Calls()) != 0 {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
	if n := p.LabelsCalls(); n != 1 {
		t.Fatalf("rex hosts list read %d times, want once", n)
	}
}

func TestATargetNamingThisMachineIsLocal(t *testing.T) {
	r, p := newRemoteRig(t)
	r.deps.Backend = r.be
	r.be.SetScreen(self, rex.ParseVT("on this machine\r\n"))
	res := r.run("capture-pane", "-w", "orch@linux")
	if res.err != nil || res.out != "on this machine\n" {
		t.Fatalf("%v %q", res.err, res.out)
	}
	r.deps.Queue, r.deps.Mail = r.queue, r.mail
	for _, h := range []string{"linux", "LINUX"} {
		if res := r.run("list-agents", "--host", h); res.err != nil {
			t.Fatal(res.err)
		}
	}
	if n := len(p.Calls()); n != 0 {
		t.Fatalf("%d calls", n)
	}
}

func TestWaitForChecksInTheOrderItAlwaysHas(t *testing.T) {
	for _, tc := range []struct {
		args []string
		msg  string
	}{
		{[]string{"-w", "nosuch", "--until", "idle", "--timeout", "-1"}, `no such pane: "nosuch"`},
		{[]string{"-w", "orch", "--until", ",", "--timeout", "-1"}, "--until needs at least one state"},
	} {
		res := newRig(t).run(append([]string{"wait-for", "agent-state"}, tc.args...)...)
		if exitCode(res.err) != 1 || !strings.Contains(res.err.Error(), tc.msg) {
			t.Fatalf("%v: %v", tc.args, res.err)
		}
	}
}

func TestRemoteWaitForLeavesABadTimeoutToTheOtherMachine(t *testing.T) {
	r, p := newRemoteRig(t)
	p.Answer = func(remote.Call) (remote.Reply, error) {
		return remote.Reply{Exit: 1, Stderr: "rex-agents: --timeout -1 is out of range\n"}, nil
	}
	res := r.run("wait-for", "agent-state", "-w", "worker@mac", "--until", "idle", "--timeout", "-1")
	if exitCode(res.err) != 1 || res.out != "rex-agents: --timeout -1 is out of range\n" {
		t.Fatalf("exit %d, out %q", exitCode(res.err), res.out)
	}
	if c := p.Calls(); len(c) != 1 || !reflect.DeepEqual(c[0].Argv, []string{"wait-for", "agent-state", "--timeout=-1", "--until=idle", "--window=worker"}) {
		t.Fatalf("%+v", c)
	}
}

func TestQueueLsHostAndWindow(t *testing.T) {
	r, p := newRemoteRig(t)
	r.deps.Backend = r.be
	r.wired()
	if res := r.run("queue", "ls", "-w", "worker", "--host", "linux"); res.err != nil {
		t.Fatalf("--host naming this machine: %v", res.err)
	}
	res := r.run("queue", "ls", "-w", "worker", "--host", "mac")
	var x *cli.ExitError
	if !errors.As(res.err, &x) || x.Code != 1 || !strings.Contains(x.Msg, "-w") || !strings.Contains(x.Msg, "--host") {
		t.Fatalf("%v", res.err)
	}
	if n := len(p.Calls()); n != 0 {
		t.Fatalf("%d calls", n)
	}
}

func TestMailToAnUnknownMachineSaysSoWithoutCallingThePaneClosed(t *testing.T) {
	r, p := newRemoteRig(t)
	r.deps.Backend = r.be
	res := r.run("send-agent-message", "-w", "worker@pc", "--subject", "s", "x")
	if exitCode(res.err) != 1 || !strings.Contains(res.err.Error(), "pc is not a known machine") || strings.Contains(res.err.Error(), "closed") || len(p.Calls()) != 0 {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
}

func TestLocalIsReservedForThisMachine(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		noHost bool
	}{
		{[]string{"list-agents", "--host", "Local"}, false},
		{[]string{"list-agents", "--host", "local"}, true},
		{[]string{"capture-pane", "-w", "worker@local"}, false},
		{[]string{"capture-pane", "-w", "worker@LOCAL"}, true},
	} {
		t.Run(fmt.Sprint(tc.args, tc.noHost), func(t *testing.T) {
			r, p := newRemoteRig(t)
			r.deps.Backend = r.be
			if tc.noHost {
				r.cfg.Host.Name = ""
				r.deps.Config = r.cfg
			}
			res := r.run(tc.args...)
			if exitCode(res.err) != 1 || !strings.Contains(res.err.Error(), "is reserved: it means this machine") ||
				strings.Contains(res.err.Error(), "rex hosts add") || len(p.Calls()) != 0 {
				t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
			}
		})
	}
}

func TestNoPaneForAHostWithNoHostNameNamesItAsUnknownLikeAnyOther(t *testing.T) {
	r, p := newRemoteRig(t)
	r.cfg.Host.Name = ""
	r.deps.Config, r.deps.Backend = r.cfg, r.be
	r.wired()
	res := r.run("queue", "-w", "worker@nosuchbox", "--", "hi")
	if exitCode(res.err) != 1 || !strings.Contains(res.err.Error(), "nosuchbox is not a known machine") || p.LabelsCalls() != 1 {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
}

// answers replies to each call in turn, repeating the last.
func answers(rs ...remote.Reply) func(remote.Call) (remote.Reply, error) {
	n := 0
	return func(remote.Call) (remote.Reply, error) {
		r := rs[min(n, len(rs)-1)]
		n++
		return r, nil
	}
}

func timeouts(calls []remote.Call) []string {
	var out []string
	for _, c := range calls {
		for _, a := range c.Argv {
			if v, ok := strings.CutPrefix(a, "--timeout="); ok {
				out = append(out, v)
			}
		}
	}
	return out
}

func TestRemoteWaitSlices(t *testing.T) {
	timedOut := remote.Reply{Exit: 2, Stderr: "rex-agents: timed out; the pane is working\n"}
	for _, tc := range []struct {
		name    string
		timeout []string
		replies []remote.Reply
		code    int
		out     string
		slices  []string
	}{
		{"no timeout waits while the other machine answers", nil,
			[]remote.Reply{timedOut, timedOut, timedOut, {Stdout: "done\n"}}, 0, "done\n", []string{"60000", "60000", "60000", "60000"}},
		{"a timeout under a slice is one call", []string{"--timeout", "5000"},
			[]remote.Reply{timedOut}, 2, timedOut.Stderr, []string{"5000"}},
		{"a timeout over a slice is split", []string{"--timeout", "150000"},
			[]remote.Reply{timedOut}, 2, timedOut.Stderr, []string{"60000", "60000", "30000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := newRemoteRig(t)
			p.Answer = answers(tc.replies...)
			res := r.run(append([]string{"wait-for", "agent-state", "-w", "worker@mac", "--until", "done"}, tc.timeout...)...)
			if exitCode(res.err) != tc.code || res.out != tc.out {
				t.Fatalf("exit %d, out %q", exitCode(res.err), res.out)
			}
			if got := timeouts(p.Calls()); !reflect.DeepEqual(got, tc.slices) {
				t.Fatalf("slices %v, want %v", got, tc.slices)
			}
		})
	}
}

func TestRemoteWaitEndsWhenTheOtherMachineStopsAnswering(t *testing.T) {
	r, p := newRemoteRig(t)
	p.block = true
	t0 := r.clock.Now()
	res := r.run("wait-for", "agent-state", "-w", "worker@mac", "--until", "done")
	if exitCode(res.err) != cli.ExitUnknown || res.err.Error() != "no reply from mac while waiting; it may be off the network" {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
	// remote.timeout plus remote.wait_slice, give or take one step of the rig's clock.
	if at := r.clock.Now().Sub(t0); at < 80*time.Second || at > 80*time.Second+r.cfg.Timing.Poll.Std() {
		t.Fatalf("ended at %v", at)
	}
}

func TestRemoteQueueWait(t *testing.T) {
	r, p := newRemoteRig(t)
	p.Answer = answers(remote.Reply{Stdout: `{"id": "q7", "pane": "block:w"}` + "\n"}, remote.Reply{Stdout: "done\n"})
	res := r.run("queue", "-w", "worker@mac", "--wait", "--", "-go")
	if res.err != nil || res.out != "queued q7 for block:w\ndone\n" {
		t.Fatalf("%v %q", res.err, res.out)
	}
	var argv [][]string
	for _, c := range p.Calls() {
		argv = append(argv, c.Argv)
	}
	want := [][]string{{"queue", "--json=true", "--window=worker", "--", "-go"}, {"wait-for", "entry", "--timeout=60000", "q7"}}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %q, want %q", argv, want)
	}

	r, p = newRemoteRig(t)
	p.Answer = answers(remote.Reply{Exit: 1, Stderr: "rex-agents: unknown flag: --json\n"})
	res = r.run("queue", "-w", "worker@mac", "--wait", "go")
	if exitCode(res.err) != 1 || res.err.Error() != "mac's rex-agents is too old for queue --wait" || len(p.Calls()) != 1 {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
}

func TestRemoteWaitForEntryOnAnOlderMachine(t *testing.T) {
	// What rex-agents 0.4.1 prints for wait-for entry, whose --timeout it does not know.
	old := remote.Reply{Exit: 1, Stderr: "rex-agents: unknown flag: --timeout\n"}
	for _, args := range [][]string{
		{"wait-for", "entry", "q7", "--host", "mac"},
		{"queue", "-w", "worker@mac", "--wait", "go"},
	} {
		r, p := newRemoteRig(t)
		p.Answer = answers(remote.Reply{Stdout: `{"id": "q7", "pane": "block:w"}` + "\n"}, old)
		if args[0] == "wait-for" {
			p.Answer = answers(old)
		}
		res := r.run(args...)
		if exitCode(res.err) != 1 || res.err.Error() != "mac's rex-agents is too old for wait-for entry" {
			t.Fatalf("%v: exit %d: %v", args, exitCode(res.err), res.err)
		}
	}
}

func TestAMachineThatChangedUnderItsNameIsRefusedByName(t *testing.T) {
	r, p := newRemoteRig(t)
	r.deps.Backend = r.be
	r.deps.Queue, r.deps.Mail = r.queue, r.mail
	p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{}, &remote.ChangedError{Name: "mac"} }
	res := r.run("list-agents", "--host", "mac")
	if exitCode(res.err) != 1 || res.err.Error() != "mac is now a different machine" {
		t.Fatalf("exit %d: %v", exitCode(res.err), res.err)
	}
}
