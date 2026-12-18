package cli_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent/fake"
)

func (r *rig) forwardSSHAgent(p *recPeer, a *remote.FakeSSHAgent) {
	r.deps.ForwardSSHAgent = app.SSHAgentForward{Directory: remote.Directory{Config: r.cfg, Hosts: &p.Fake, Routes: &remote.MemoryRoutes{}}, Agent: a}
}

func TestForwardSSHAgentPrintsTheSessionAndExitsAsRexDid(t *testing.T) {
	for _, exit := range []int{130, 1} {
		r, p := newRemoteRig(t)
		a := &remote.FakeSSHAgent{SessionID: "session:s1", Exit: exit}
		r.forwardSSHAgent(p, a)
		res := r.run("forward-ssh-agent", "--host", "mac", "-w", "worker", "--agent", "/a.sock")
		want := []string{`session mac.example.ts.net "worker"`, `forward mac.example.ts.net session:s1 "/a.sock"`}
		if exitCode(res.err) != exit || !slices.Equal(a.Asked, want) {
			t.Fatalf("exit %d (%v), want %d; asked %q", exitCode(res.err), res.err, exit, a.Asked)
		}
		if res.out != "rex-agents: session session:s1 on mac can use this machine's SSH agent until this stops (Ctrl-C)\n" {
			t.Fatalf("stderr %q", res.out)
		}
	}
}

func TestForwardSSHAgentRefusals(t *testing.T) {
	for _, tc := range []struct {
		args []string
		err  error
		msg  string
	}{
		{nil, nil, `required flag(s) "host" not set`},
		{[]string{"--host", "local"}, nil, "--host local: local is reserved: it means this machine; name another machine"},
		{[]string{"--host", "linux"}, nil, "forward-ssh-agent needs --host, another machine"},
		{[]string{"--host", "pc"}, nil, "pc is not in [hosts] or in rex hosts list; add it with rex hosts add pc ENDPOINT"},
		{[]string{"--host", "mac"}, errors.New(`no such pane: "nope"`), `mac: no such pane: "nope"`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			r, p := newRemoteRig(t)
			r.forwardSSHAgent(p, &remote.FakeSSHAgent{SessionErr: tc.err})
			res := r.run(append([]string{"forward-ssh-agent"}, tc.args...)...)
			if code := cli.Report(res.err, io.Discard); code != 1 || res.err.Error() != tc.msg {
				t.Fatalf("exit %d: %v", code, res.err)
			}
		})
	}
}

// startOnMac answers start-agent as mac's rex-agents would: a ready start
// of claude in pane block:new, printed as JSON for --json=true.
func startOnMac(c remote.Call) (remote.Reply, error) {
	if slices.Contains(c.Argv, "--json=true") {
		return remote.Reply{Stdout: `{
  "outcome": "ready",
  "pane": "block:new",
  "session": "S",
  "name": "CE-1",
  "harness": "claude",
  "tab": "agents",
  "argv": [
    "claude"
  ]
}
`}, nil
	}
	return remote.Reply{Stdout: "ready: claude in pane block:new (CE-1)\nargv: claude\n"}, nil
}

var startOnMacArgs = []string{"start-agent", "claude", "--name", "CE-1", "--cwd", "/w", "--session", "S", "--host", "mac"}

func (r *rig) lending(p remote.Peer, k *fake.Keeper) {
	r.deps.LendingStart = app.LendingStart{Peer: p, Lender: app.Lender{Keeper: k, Program: "rex-agents"}}
}

func TestStartAgentSaysWhatItLent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flags  []string
		listed bool
		k      fake.Keeper
		line   string
	}{
		{"listed host", nil, true, fake.Keeper{Where: "ssh-agent@mac"}, "rex-agents: started forwarding the SSH agent to mac in a pane of tab ssh-agent@mac; close that pane to stop it\n"},
		{"flag", []string{"--forward-ssh-agent"}, false, fake.Keeper{Where: "ssh-agent@mac"}, "rex-agents: started forwarding the SSH agent to mac in a pane of tab ssh-agent@mac; close that pane to stop it\n"},
		{"flag false", []string{"--forward-ssh-agent=false"}, true, fake.Keeper{}, ""},
		{"already forwarded", nil, true, fake.Keeper{IsUp: true}, "rex-agents: SSH agent already forwarded to session S on mac\n"},
		{"not forwarded", nil, true, fake.Keeper{StartErr: errors.New("not in a Rex session")},
			"rex-agents: SSH agent not forwarded: not in a Rex session; run by hand: rex-agents forward-ssh-agent --host h-mac -w block:new\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := newRemoteRig(t)
			if tc.listed {
				r.cfg.SSHAgent.Hosts = []string{"mac"}
				r.deps.Config = r.cfg
			}
			k := tc.k
			r.lending(p, &k)
			p.Answer = startOnMac
			var stderr bytes.Buffer
			r.errw = &stderr
			res := r.run(append(startOnMacArgs, tc.flags...)...)
			if res.err != nil || res.out != "ready: claude in pane block:new (CE-1)\nargv: claude\n" || stderr.String() != tc.line {
				t.Fatalf("err %v, stdout %q, stderr %q", res.err, res.out, stderr.String())
			}
			if argv := p.Calls()[0].Argv; slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "forward-ssh-agent") }) {
				t.Fatalf("sent %q", argv)
			}
		})
	}
}

func TestStartAgentPrintsTheSameWhetherItLendsOrNot(t *testing.T) {
	for _, extra := range [][]string{nil, {"--json"}} {
		var got []string
		for _, lend := range []string{"--forward-ssh-agent=false", "--forward-ssh-agent"} {
			r, p := newRemoteRig(t)
			r.lending(p, &fake.Keeper{})
			p.Answer = startOnMac
			r.errw = io.Discard
			res := r.run(append(append(append([]string(nil), startOnMacArgs...), lend), extra...)...)
			got = append(got, fmt.Sprintf("exit %d\n%s", exitCode(res.err), res.out))
		}
		if got[0] != got[1] {
			t.Errorf("%v: without lending:\n%s\nwith:\n%s", extra, got[0], got[1])
		}
	}
}

func TestForwardSSHAgentFlagNeedsAnotherMachine(t *testing.T) {
	for _, host := range []string{"", "linux"} {
		r, p := newRemoteRig(t)
		args := []string{"start-agent", "claude", "--name", "CE-1", "--cwd", "/w", "--session", "S", "--forward-ssh-agent"}
		if host != "" {
			args = append(args, "--host", host)
		}
		res := r.run(args...)
		if exitCode(res.err) != 1 || res.err.Error() != "--forward-ssh-agent needs --host, another machine" || len(p.Calls()) != 0 {
			t.Fatalf("--host %q: exit %d: %v", host, exitCode(res.err), res.err)
		}
	}
}

func TestStartAgentPrintsAReplyThatIsNotAStartResultAsItCame(t *testing.T) {
	r, p := newRemoteRig(t)
	k := &fake.Keeper{}
	r.lending(p, k)
	p.Answer = func(remote.Call) (remote.Reply, error) { return remote.Reply{Stdout: "{}\n"}, nil }
	var stderr bytes.Buffer
	r.errw = &stderr
	res := r.run(append(startOnMacArgs, "--forward-ssh-agent")...)
	if res.err != nil || res.out != "{}\n" || stderr.Len() != 0 || len(k.Asked) != 0 {
		t.Fatalf("err %v, stdout %q, stderr %q, asked %q", res.err, res.out, stderr.String(), k.Asked)
	}
}
