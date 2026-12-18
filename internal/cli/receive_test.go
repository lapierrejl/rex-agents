package cli_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// receiving is a rig on a machine named linuxbox that knows the machine mac
// from [hosts] and Studio from rex's host list.
func receiving(t *testing.T) *rig {
	r := newRig(t)
	r.cfg.Host.Name = "linuxbox"
	r.cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
	r.deps.Config = r.cfg
	r.deps.Peer = &remote.Fake{HostLabels: []string{"Studio"}}
	r.wired()
	r.be.status, r.be.screen = rec("claude-code", "idle"), screenFile(t, "claude_ready.vt")
	return r
}

var fromMac = []string{"receive", "--from-host", "mac", "--from-pane", "block:far", "--from-label", "orch", "--"}

// reply runs a receive command line, which must print exactly one reply line
// and exit 0.
func (r *rig) reply(args ...string) remote.Reply {
	r.t.Helper()
	res := r.run(args...)
	if res.err != nil {
		r.t.Fatalf("receive exited %d: %v", exitCode(res.err), res.err)
	}
	if strings.Count(res.out, "\n") != 1 {
		r.t.Fatalf("want one line, got %q", res.out)
	}
	rep, ok := remote.DecodeReply(res.out)
	if !ok {
		r.t.Fatalf("no reply line in %q", res.out)
	}
	return rep
}

func TestReceiveRunsACommandAsACallerOutsideAPane(t *testing.T) {
	for _, argv := range [][]string{
		{"list-agents", "--json"},
		{"wait-for", "agent-state", "-w", "worker", "--until", "idle"},
		{"peek-prompt", "-w", "worker"},
		{"peek-input", "-w", "worker"},
		{"capture-pane", "-w", "worker"},
		{"respond", "-w", "worker", "1", "--prompt", "nope"},
		{"close-window", "-w", "worker"},
		{"queue", "-w", "worker", "go ahead"},
		{"queue", "ls"},
		{"queue", "rm", "q9"},
		{"start-agent", "claude", "--name", "CE-2", "--cwd", "/work/p", "--session", sess},
		// Outside a pane there is no session to default to.
		{"start-agent", "claude", "--name", "CE-2", "--cwd", "/work/p"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			direct := receiving(t)
			direct.deps.Backend = noSelf{direct.be}
			var stdout, stderr bytes.Buffer
			direct.w, direct.errw = &stdout, &stderr
			want := remote.Reply{Exit: cli.Report(direct.run(argv...).err, &stderr)}
			want.Stdout, want.Stderr = stdout.String(), stderr.String()

			got := receiving(t).reply(append(fromMac, argv...)...)
			if got != want {
				t.Fatalf("through receive:\n%+v\nrun directly:\n%+v", got, want)
			}
		})
	}
}

func TestReceiveRefuses(t *testing.T) {
	for name, args := range map[string][]string{
		"read-agent-messages": append(fromMac, "read-agent-messages", "-w", "worker", "--unread"),
		"receive itself":      append(fromMac, fromMac...),
		"hook":                append(fromMac, "hook", "claude", "stop"),
		"config":              append(fromMac, "config", "show"),
		"an unknown command":  append(fromMac, "nope"),
		"an unknown host":     {"receive", "--from-host", "elsewhere", "--", "list-agents"},
		"no host":             {"receive", "--", "list-agents"},
		"no --":               {"receive", "--from-host", "mac", "list-agents"},
		"a bad flag":          {"receive", "--from-host", "mac", "--bogus", "--", "list-agents"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := receiving(t).reply(args...); got.Exit == 0 || !strings.Contains(got.Stderr, "receive:") {
				t.Fatalf("%+v", got)
			}
		})
	}
	t.Run("a config that does not load", func(t *testing.T) {
		root := cli.NewRoot(func() (cli.Deps, error) { return cli.Deps{}, errors.New("config.toml: bad value") }, "")
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs(append(fromMac, "list-agents"))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if got, ok := remote.DecodeReply(out.String()); !ok || got.Exit == 0 || !strings.Contains(got.Stderr, "bad value") {
			t.Fatalf("%v %+v", ok, got)
		}
	})
}

func TestReceiveAcceptsAHostFromRexsHostList(t *testing.T) {
	got := receiving(t).reply("receive", "--from-host", "studio", "--", "list-agents")
	if got.Exit != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestReceiveRefusesThisMachinesOwnName(t *testing.T) {
	r := receiving(t)
	r.deps.Peer = &remote.Fake{HostLabels: []string{"LinuxBox"}}
	got := r.reply("receive", "--from-host", "LINUXBOX", "--", "list-agents")
	if got.Exit == 0 || !strings.Contains(got.Stderr, "this machine's own host.name") {
		t.Fatalf("%+v", got)
	}
}

func TestReceiveRefusesANameListedHereForAnotherMachine(t *testing.T) {
	r := receiving(t)
	r.deps.Peer = &remote.Fake{
		HostLabels: []string{"Studio"},
		IDs:        map[string]backend.ServerID{"": {Host: "h-me", Instance: "i0"}, "Studio": {Host: "h-studio", Instance: "i1"}},
	}
	got := r.reply("receive", "--from-host", "studio", "--from-id", "h-other", "--", "list-agents")
	if !remote.SenderRefused(got) || !strings.Contains(got.Stderr, `"studio" is another machine here`) {
		t.Fatalf("%+v", got)
	}
}

func TestReceiveNamesARefusedSenderWithNoNameByItsID(t *testing.T) {
	r := receiving(t)
	r.deps.Peer = &remote.Fake{HostLabels: []string{"Studio"}, IDs: map[string]backend.ServerID{"": {Host: "h-me", Instance: "i0"}}}
	got := r.reply("receive", "--from-id", "h-far", "--", "list-agents")
	if !remote.TryLater(got) || !strings.Contains(got.Stderr, "the machine with host id h-far is not a host in [hosts] or in rex hosts list, so a reply could not reach it") {
		t.Fatalf("%+v", got)
	}
}

func TestReceiveRefusesASenderWithNoNameAndNoIDByItsEmptyName(t *testing.T) {
	if got := receiving(t).reply("receive", "--", "list-agents"); !strings.Contains(got.Stderr, `"" is not a host`) {
		t.Fatalf("%+v", got)
	}
}

func TestReceiveRefusesWhenRexsHostListFails(t *testing.T) {
	r := receiving(t)
	r.deps.Peer = &remote.Fake{LabelsErr: errors.New("rex is down")}
	if got := r.reply("receive", "--from-host", "studio", "--", "list-agents"); got.Exit == 0 || !strings.Contains(got.Stderr, "rex is down") {
		t.Fatalf("%+v", got)
	}
}

func TestReceiveCutsALongReply(t *testing.T) {
	r := receiving(t)
	r.deps.Config.Limits.RemoteReplyBytes = 40
	got := r.reply(append(fromMac, "capture-pane", "-w", "worker")...)
	if !got.Truncated || got.Exit != 0 || len(got.Stdout)+len(got.Stderr) > 40 {
		t.Fatalf("%+v", got)
	}
}

func TestReceiveStoresAResentMessageOnce(t *testing.T) {
	r := receiving(t)
	send := []string{"receive", "--from-host", "mac", "--from-pane", "block:far", "--from-label", "orch",
		"--message-id", "m1", "--", "send-agent-message", "-w", "worker", "--subject", "s", "hello"}
	first, again := r.reply(send...), r.reply(send...)
	if first.Exit != 0 || again != first {
		t.Fatalf("first %+v, again %+v", first, again)
	}
	w, _ := r.be.Resolve(bg, "worker")
	msgs, _ := r.mail.Unread(bg, w)
	if len(msgs) != 1 {
		t.Fatalf("%+v", msgs)
	}
	if m := msgs[0]; m.From.Pane.Host != "mac" || m.From.Pane.Pane != "block:far" || m.From.Label != "orch" || m.OriginID != "m1" {
		t.Fatalf("%+v", m)
	}
}

func TestMailFromAnotherMachineShowsItsHost(t *testing.T) {
	r := receiving(t)
	if got := r.reply(append(fromMac, "send-agent-message", "-w", "worker", "--subject", "s", "hello")...); got.Exit != 0 {
		t.Fatalf("%+v", got)
	}
	w, _ := r.be.Resolve(bg, "worker")
	sum, _ := r.mail.Summary(bg, w)
	if line := core.WakeLine(sum, r.cfg.Rules()); !strings.Contains(line, "from orch@mac.") {
		t.Fatalf("%q", line)
	}
	if res := r.run("read-agent-messages", "-w", "worker", "--unread"); !strings.Contains(res.out, "untrusted content from orch@mac (…ck:far)") {
		t.Fatalf("%s", res.out)
	}
}

func TestQueueFromAnotherMachineIsByLabelAtHost(t *testing.T) {
	r := receiving(t)
	r.reply(append(fromMac, "queue", "-w", "worker", "one")...)
	r.reply("receive", "--from-host", "mac", "--", "queue", "-w", "worker", "two")
	res := r.run("queue", "ls", "--json")
	rows := decode(t, res.out)["entries"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["by"] != "orch@mac" || rows[1].(map[string]any)["by"] != "@mac" {
		t.Fatalf("%s", res.out)
	}
}

func TestReadCleansAPaneIDFromAnotherMachine(t *testing.T) {
	r := receiving(t)
	r.reply("receive", "--from-host", "mac", "--from-pane", "b:x\x1b[2J", "--", "send-agent-message", "-w", "worker", "--subject", "s", "hi")
	if res := r.run("read-agent-messages", "-w", "worker", "--unread"); strings.Contains(res.out, "\x1b") || !strings.Contains(res.out, "from @mac (…:x [2J)") {
		t.Fatalf("%q", res.out)
	}
}

func TestReceivedMailWithNoSenderPaneFailsAsOutsideAPane(t *testing.T) {
	argv := []string{"send-agent-message", "-w", "worker", "--subject", "s", "hi"}
	direct := receiving(t)
	direct.deps.Backend = noSelf{direct.be}
	var stdout, stderr bytes.Buffer
	direct.w, direct.errw = &stdout, &stderr
	want := remote.Reply{Exit: cli.Report(direct.run(argv...).err, &stderr)}
	want.Stdout, want.Stderr = stdout.String(), stderr.String()
	if want.Exit == 0 {
		t.Fatalf("a send outside a pane should fail: %+v", want)
	}

	r := receiving(t)
	got := r.reply(append([]string{"receive", "--from-host", "mac", "--from-label", "orch", "--"}, argv...)...)
	if got != want {
		t.Fatalf("through receive:\n%+v\nrun directly:\n%+v", got, want)
	}
	w, _ := r.be.Resolve(bg, "worker")
	if msgs, _ := r.mail.Unread(bg, w); len(msgs) != 0 {
		t.Fatalf("stored %+v", msgs)
	}
}

// remote.SenderRefused reads receive's refusal of a sender it does not know.
func TestReceivesRefusalOfAnUnknownSenderIsSenderRefused(t *testing.T) {
	reply := receiving(t).reply("receive", "--from-host", "stranger", "--", "list-agents")
	if !remote.SenderRefused(reply) {
		t.Fatalf("not read as the refusal: %+v", reply)
	}
}

func TestReceiveWithNoHostNameLetsInAListedSender(t *testing.T) {
	r := receiving(t)
	r.deps.Config.Host.Name = ""
	if got := r.reply(append(fromMac, "list-agents")...); got.Exit != 0 {
		t.Fatalf("%+v", got)
	}
}
