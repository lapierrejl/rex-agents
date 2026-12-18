package cli_test

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// dialogScreen is a screen recorded from a real dialog (agent/testdata).
func dialogScreen(t *testing.T, name string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile("../agent/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

// keyed is a backend where pressing keys can change the pane: after `after`
// keys the pane reads as `then`.
type keyed struct {
	*scripted
	after      int
	thenStatus *backend.StatusRecord
	thenScreen backend.Screen
	pressed    int
}

func (k *keyed) SendKey(ctx context.Context, p backend.PaneRef, keys ...string) error {
	if err := k.scripted.SendKey(ctx, p, keys...); err != nil {
		return err
	}
	if k.pressed++; k.pressed == k.after {
		k.SetStatus(p, k.thenStatus)
		k.SetScreen(p, k.thenScreen)
	}
	return nil
}

func keys(f *fake.Fake) []string {
	var out []string
	for _, k := range f.SentKeys() {
		out = append(out, k.Key)
	}
	return out
}

// withDialogs wires dialogs.trust for claude and the Dialogs answerer onto k.
func withDialogs(t *testing.T, r *rig, k *keyed, trust string) {
	t.Helper()
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Dialogs.Trust = trust
	cfg.Agents["claude"] = c
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.deps.Config, r.deps.Adapters, r.deps.Backend = cfg, reg, k
	r.cfg = cfg
	dlg := r.deps.Dialogs
	dlg.Backend, dlg.Adapters = k, reg
	dlg.Poll, dlg.Timeout = cfg.Timing.Poll.Std(), cfg.Timing.StartTimeout.Std()
}

func claudeTrustRig(t *testing.T, trust string, after int) (*rig, *keyed) {
	r := newRig(t)
	trustRec := &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: "permission", Msg: "trust this folder"}
	r.be.status, r.be.screen = trustRec, dialogScreen(t, "claude_trust.vt")
	k := &keyed{scripted: r.be, after: after, thenStatus: rec("claude-code", "idle"), thenScreen: screenFile(t, "claude_ready.vt")}
	withDialogs(t, r, k, trust)
	return r, k
}

func TestStartAgentAcceptsTheTrustDialogOnlyWhenConfigured(t *testing.T) {
	r, k := claudeTrustRig(t, config.TrustAccept, 2)
	res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	if res.err != nil {
		t.Fatalf("%v\n%s", res.err, res.out)
	}
	if got := decode(t, res.out)["outcome"]; got != "ready" {
		t.Fatalf("outcome %v\n%s", got, res.out)
	}
	if got := keys(k.Fake); !reflect.DeepEqual(got, []string{"down", "enter"}) {
		t.Fatalf("keys %v: the exact keys that choose trust, never a bare Enter", got)
	}
	if len(k.SentText()) != 0 {
		t.Fatal("no text may be typed")
	}

	r, k = claudeTrustRig(t, "", 2)
	res = r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	if got := decode(t, res.out)["outcome"]; got != "trust_prompt" {
		t.Fatalf("outcome %v\n%s", got, res.out)
	}
	if got := keys(k.Fake); len(got) != 0 {
		t.Fatalf("no trust policy configured, but keys were pressed: %v", got)
	}
}

func TestStartAgentFailsWhenTheTrustKeysDoNotClearTheDialog(t *testing.T) {
	r, _ := claudeTrustRig(t, config.TrustAccept, 99)
	res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	if res.err == nil || !strings.Contains(res.err.Error(), "still showing") {
		t.Fatalf("err %v\n%s", res.err, res.out)
	}
}

func TestStartAgentLeavesUnrecognisedScreensAlone(t *testing.T) {
	r := newRig(t)
	r.be.status, r.be.screen = rec("claude-code", "blocked"), screenFile(t, "claude_ready.vt")
	k := &keyed{scripted: r.be, after: 1, thenStatus: rec("claude-code", "idle"), thenScreen: screenFile(t, "claude_ready.vt")}
	withDialogs(t, r, k, config.TrustAccept)
	r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	if got := keys(k.Fake); len(got) != 0 {
		t.Fatalf("a screen that is not the trust dialog got keys: %v", got)
	}
}

func permissionRig(t *testing.T) (*rig, *keyed) {
	r := newRig(t)
	k := &keyed{scripted: r.be, after: 1, thenStatus: rec("claude-code", "working"), thenScreen: screenFile(t, "claude_ready.vt")}
	r.deps.Backend = k
	b := &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: "permission", Msg: "approve Bash: touch recorded-2", OwnerPID: 7}
	r.pane("aaaa1111", "worker", b, dialogScreen(t, "claude_permission.vt"))
	return r, k
}

func TestPeekPromptListsTheOptionsAndRespondChoosesOne(t *testing.T) {
	r, k := permissionRig(t)
	m := decode(t, r.run("peek-prompt", "-w", "worker", "--json").out)
	p := m["prompt"].(map[string]any)
	if opts := p["options"].([]any); len(opts) != 4 || opts[3].(map[string]any)["label"] != "No" {
		t.Fatalf("options %v", p)
	}
	if text := r.run("peek-prompt", "-w", "worker").out; !strings.Contains(text, "  4. No") || !strings.Contains(text, "respond -w") {
		t.Fatalf("%s", text)
	}
	if len(keys(k.Fake)) != 0 {
		t.Fatal("peek-prompt must press nothing")
	}
	id := p["id"].(string)
	res := r.run("respond", "-w", "worker", "4", "--prompt", id)
	if res.err != nil {
		t.Fatalf("%v\n%s", res.err, res.out)
	}
	if got := keys(k.Fake); !reflect.DeepEqual(got, []string{"4"}) {
		t.Fatalf("keys %v", got)
	}
}

func TestRespondRefusesWhatItWasNotShown(t *testing.T) {
	for name, tc := range map[string]struct {
		args  []string
		setup func(*rig, *keyed)
	}{
		"another prompt id": {[]string{"1", "--prompt", "000000000000"}, nil},
		"an absent option":  {[]string{"9", "--prompt", "$ID"}, nil},
		"not a number":      {[]string{"yes", "--prompt", "$ID"}, nil},
		"the prompt changed": {[]string{"1", "--prompt", "$ID"}, func(r *rig, k *keyed) {
			// A second real prompt, another command, in the same pane.
			k.SetScreen(backend.PaneRef{Host: "local", Session: sess, Pane: "block:aaaa1111"}, dialogScreen(t, "claude_permission2.vt"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r, k := permissionRig(t)
			id := decode(t, r.run("peek-prompt", "-w", "worker", "--json").out)["prompt"].(map[string]any)["id"].(string)
			if tc.setup != nil {
				tc.setup(r, k)
			}
			args := []string{"respond", "-w", "worker"}
			for _, a := range tc.args {
				args = append(args, strings.ReplaceAll(a, "$ID", id))
			}
			res := r.run(args...)
			if exitCode(res.err) != cli.ExitFailed {
				t.Fatalf("exit %d, err %v", exitCode(res.err), res.err)
			}
			if got := keys(k.Fake); len(got) != 0 {
				t.Fatalf("refused, but keys were pressed: %v", got)
			}
		})
	}
}

func TestRespondLeavesAnUnrecognisedPaneAlone(t *testing.T) {
	r := newRig(t)
	k := &keyed{scripted: r.be}
	r.deps.Backend = k
	r.pane("aaaa1111", "worker", &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: "question", OwnerPID: 7}, screenFile(t, "claude_ready.vt"))
	res := r.run("respond", "-w", "worker", "1", "--prompt", "x")
	if exitCode(res.err) != cli.ExitFailed || len(keys(k.Fake)) != 0 {
		t.Fatalf("err %v keys %v", res.err, keys(k.Fake))
	}
}

func TestRespondRefusesAPaneThatIsNotWaiting(t *testing.T) {
	r, k := permissionRig(t)
	id := decode(t, r.run("peek-prompt", "-w", "worker", "--json").out)["prompt"].(map[string]any)["id"].(string)
	k.SetStatus(backend.PaneRef{Host: "local", Session: sess, Pane: "block:aaaa1111"}, &backend.StatusRecord{App: "claude-code", State: "working", OwnerPID: 7})
	res := r.run("respond", "-w", "worker", "1", "--prompt", id)
	if exitCode(res.err) != cli.ExitFailed || len(keys(k.Fake)) != 0 {
		t.Fatalf("err %v keys %v", res.err, keys(k.Fake))
	}
}

// flipping returns the first screen to the first read and the second to every
// read after it: the pane changes between respond's two reads.
type flipping struct {
	*keyed
	second backend.Screen
	reads  int
}

func (f *flipping) Capture(ctx context.Context, p backend.PaneRef) (backend.Screen, error) {
	f.reads++
	if f.reads > 1 {
		return f.second, nil
	}
	return f.keyed.Capture(ctx, p)
}

func TestRespondRefusesAPromptThatChangesBeforeTheFirstKey(t *testing.T) {
	r, k := permissionRig(t)
	id := decode(t, r.run("peek-prompt", "-w", "worker", "--json").out)["prompt"].(map[string]any)["id"].(string)
	f := &flipping{keyed: k, second: dialogScreen(t, "claude_permission2.vt")}
	r.deps.Backend = f
	res := r.run("respond", "-w", "worker", "1", "--prompt", id)
	if exitCode(res.err) != cli.ExitFailed || len(keys(k.Fake)) != 0 {
		t.Fatalf("err %v keys %v", res.err, keys(k.Fake))
	}
}

func TestRespondTakesThePaneDialogLock(t *testing.T) {
	r, _ := permissionRig(t)
	id := decode(t, r.run("peek-prompt", "-w", "worker", "--json").out)["prompt"].(map[string]any)["id"].(string)
	acquired := 0
	r.deps.Dialogs = &app.Dialogs{Lock: func(context.Context, string) (func(), error) {
		acquired++
		return func() {}, nil
	}}
	if res := r.run("respond", "-w", "worker", "4", "--prompt", id); res.err != nil {
		t.Fatal(res.err)
	}
	if acquired != 1 {
		t.Fatalf("respond took the dialog lock %d times, want once", acquired)
	}
}

func TestStartAgentRegistersThePaneItStarts(t *testing.T) {
	r, k := claudeTrustRig(t, "", 2)
	marks := memory.NewMarks()
	r.deps.Dialogs.Marks = marks
	res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	pane := decode(t, res.out)["pane"].(string)
	m, _ := marks.Get(context.Background(), backend.PaneRef{Host: "local", Session: sess, Pane: pane})
	if m.StartedAt.IsZero() || len(keys(k.Fake)) != 0 {
		t.Fatalf("started %v, keys %v", m.StartedAt, keys(k.Fake))
	}
}
