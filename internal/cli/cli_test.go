package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/deliver"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store/memory"

	"os"
)

const sess = "session:s"

var self = backend.PaneRef{Host: "local", Session: sess, Pane: "block:orch"}

// scripted is a fake backend whose newly created panes get a status and a
// screen, so start-agent has something to read.
type scripted struct {
	*fake.Fake
	status  *backend.StatusRecord
	screen  backend.Screen
	created []backend.PaneSpec
	exit    bool // the new pane has exited by the first look
}

func (s *scripted) CreatePane(c context.Context, spec backend.PaneSpec) (backend.PaneRef, error) {
	ref, err := s.Fake.CreatePane(c, spec)
	if err != nil {
		return ref, err
	}
	s.created = append(s.created, spec)
	s.Fake.SetStatus(ref, s.status)
	s.Fake.SetScreen(ref, s.screen)
	if s.exit {
		_ = s.Fake.ClosePane(c, ref)
	}
	return ref, nil
}

func screenFile(t *testing.T, name string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile("../backend/rex/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

type rig struct {
	t      *testing.T
	routes remote.MemoryRoutes
	be     *scripted
	clock  *clock.Fake
	deps   cli.Deps
	cfg    config.Config
	queue  *memory.Queue
	mail   *memory.Mail
	// outbox is set by newRemoteRig.
	outbox *memory.Outbox
	stdin  string
	w      io.Writer // stdout, when a test wants its own
	errw   io.Writer // stderr, when a test wants it apart from stdout
	// tick runs after each move of the clock while a command runs, to act
	// as the watcher or the agent would.
	tick func(now time.Time)
}

func newRig(t *testing.T) *rig {
	cfg := config.Defaults()
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, be: &scripted{Fake: fake.New()}, clock: clock.NewFake(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)), cfg: cfg}
	r.be.AddPane(self, "orch", 1)
	r.be.SetSelf(self)
	r.queue, r.mail = memory.NewQueue(cfg.Rules()), memory.NewMail()
	marks := memory.NewMarks()
	unlocked := func(context.Context, string) (func(), error) { return func() {}, nil }
	r.deps = cli.Deps{
		Config: cfg, Backend: r.be, Adapters: reg, Clock: r.clock,
		Queue: r.queue, Mail: r.mail, Marks: marks,
		Dialogs:       &app.Dialogs{Backend: r.be, Adapters: reg, Clock: r.clock, Marks: marks, Lock: unlocked},
		Environ:       func() []string { return nil },
		EnsureWatcher: func(context.Context, io.Writer) {},
		OnClosed:      func(context.Context, backend.PaneRef) error { return nil },
	}
	r.deps.Deliverer = &deliver.Deliverer{Backend: r.be, Mail: r.mail, Queue: r.queue, Marks: marks, Clock: r.clock, Rules: cfg.Rules(), Machines: r.withDirectory().Directory}
	return r
}

type result struct {
	out string
	err error
}

// withDirectory is the rig's deps with the directory of the machines its peer
// knows, which keeps what it learns from one command to the next.
func (r *rig) withDirectory() cli.Deps {
	d := r.deps
	hosts, ok := d.Peer.(remote.Hosts)
	if !ok {
		hosts = &remote.Fake{}
	}
	d.Directory = remote.Directory{Config: d.Config, Hosts: hosts, Routes: &r.routes}
	return d
}

// run executes a command line, moving the fake clock along while it waits.
func (r *rig) run(args ...string) result {
	r.t.Helper()
	root := cli.NewRoot(func() (cli.Deps, error) { return r.withDirectory(), nil }, "")
	var out bytes.Buffer
	if r.w != nil {
		root.SetOut(r.w)
	} else {
		root.SetOut(&out)
	}
	if r.errw != nil {
		root.SetErr(r.errw)
	} else {
		root.SetErr(&out)
	}
	root.SetIn(strings.NewReader(r.stdin))
	root.SetArgs(args)
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(context.Background()) }()
	deadline := time.Now().Add(10 * time.Second)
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
			r.clock.Advance(r.cfg.Timing.Poll.Std())
			if r.tick != nil {
				r.tick(r.clock.Now())
			}
		}
		time.Sleep(time.Millisecond)
	}
}

func exitCode(err error) int {
	var x *cli.ExitError
	if errors.As(err, &x) {
		return x.Code
	}
	if err != nil {
		return -1
	}
	return 0
}

func rec(app, state string) *backend.StatusRecord {
	return &backend.StatusRecord{App: app, State: state}
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("%v in %q", err, s)
	}
	return m
}

func TestStartAgentReady(t *testing.T) {
	r := newRig(t)
	r.be.status, r.be.screen = rec("claude-code", "idle"), screenFile(t, "claude_ready.vt")
	res := r.run("start-agent", "claude", "--name", "CE-1", "--cwd", "/work/p", "--json")
	if res.err != nil {
		t.Fatalf("%v\n%s", res.err, res.out)
	}
	m := decode(t, res.out)
	if m["outcome"] != "ready" || m["name"] != "CE-1" || m["tab"] != "agents" || m["session"] != sess {
		t.Fatalf("%v", m)
	}
	spec := r.be.created[0]
	if spec.Focus || spec.TabLabel != "agents" || spec.Label != "CE-1" || spec.Cwd != "/work/p" || spec.Session != sess {
		t.Fatalf("%+v", spec)
	}
}

func TestStartAgentFlagsReplaceConfiguredOnes(t *testing.T) {
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Flags = []string{"--model", "sonnet"}
	cfg.Agents["claude"] = c
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"start-agent", "claude", "--name", "a", "--cwd", "/w"}, "claude --model sonnet"},
		{[]string{"start-agent", "claude", "--name", "a", "--cwd", "/w", "--", "--permission-mode", "default"}, "claude --permission-mode default"},
		{[]string{"start-agent", "claude", "--name", "a", "--cwd", "/w", "--"}, "claude"},
	} {
		r := newRig(t)
		r.deps.Config = cfg
		r.deps.Adapters, _ = agent.NewRegistry(cfg)
		r.be.status, r.be.screen = rec("claude-code", "idle"), screenFile(t, "claude_ready.vt")
		res := r.run(append([]string{tc.args[0], "--json"}, tc.args[1:]...)...)
		if res.err != nil {
			t.Fatalf("%v\n%s", res.err, res.out)
		}
		if got := strings.Join(r.be.created[0].Argv, " "); got != tc.want {
			t.Errorf("%v: argv %q, want %q", tc.args, got, tc.want)
		}
		var argv []string
		for _, a := range decode(t, res.out)["argv"].([]any) {
			argv = append(argv, a.(string))
		}
		if strings.Join(argv, " ") != tc.want {
			t.Errorf("--json must echo the final argv, got %v", argv)
		}
	}
}

func TestStartAgentOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, harness, file string
		rec                 *backend.StatusRecord
		exit                bool
		want                string
	}{
		{"claude trust dialog", "claude", "claude_trust.vt", rec("claude-code", "blocked"), false, "trust_prompt"},
		{"codex trust dialog", "codex", "codex_start.vt", rec("codex", "blocked"), false, "trust_prompt"},
		{"never reports", "omp", "omp_start.vt", nil, false, "timeout"},
		{"exits at once", "claude", "claude_ready.vt", rec("claude-code", "idle"), true, "exited"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.be.status, r.be.screen, r.be.exit = tc.rec, screenFile(t, tc.file), tc.exit
			res := r.run("start-agent", tc.harness, "--name", "x", "--cwd", "/w", "--json")
			if exitCode(res.err) != cli.ExitFailed {
				t.Fatalf("exit %d, err %v", exitCode(res.err), res.err)
			}
			if got := decode(t, res.out)["outcome"]; got != tc.want {
				t.Fatalf("outcome %v, want %s\n%s", got, tc.want, res.out)
			}
			if tc.want == "trust_prompt" && len(r.be.SentText()) != 0 {
				t.Fatal("nothing may be typed into a trust dialog")
			}
		})
	}
}

func TestStartAgentTimeoutUsesTheConfiguredTimeout(t *testing.T) {
	r := newRig(t)
	r.be.status, r.be.screen = nil, screenFile(t, "omp_start.vt")
	start := r.clock.Now()
	res := r.run("start-agent", "omp", "--name", "x", "--cwd", "/w", "--json")
	if decode(t, res.out)["outcome"] != "timeout" {
		t.Fatal(res.out)
	}
	if waited := r.clock.Now().Sub(start); waited < r.cfg.Timing.StartTimeout.Std() {
		t.Fatalf("gave up after %v", waited)
	}
}

func TestStartAgentNeedsASession(t *testing.T) {
	r := newRig(t)
	r.be.SetSelf(backend.PaneRef{}) // not in a pane
	r.be.Fake = fake.New()
	res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w")
	if exitCode(res.err) != cli.ExitFailed || !strings.Contains(res.err.Error(), "--session") {
		t.Fatalf("%v", res.err)
	}
	r.be.status, r.be.screen = rec("claude-code", "idle"), screenFile(t, "claude_ready.vt")
	if res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--session", "session:other", "--json"); res.err != nil {
		t.Fatalf("%v", res.err)
	}
	if r.be.created[0].Session != "session:other" {
		t.Fatalf("%+v", r.be.created[0])
	}
}

func TestStartAgentUnknownHarness(t *testing.T) {
	res := newRig(t).run("start-agent", "cursor", "--name", "x", "--cwd", "/w")
	if exitCode(res.err) != cli.ExitFailed || !strings.Contains(res.err.Error(), "claude, codex, omp") {
		t.Fatalf("%v", res.err)
	}
}

// pane adds a worker pane that reports a status and shows a screen.
func (r *rig) pane(id, label string, rc *backend.StatusRecord, screen backend.Screen) backend.PaneRef {
	ref := backend.PaneRef{Host: "local", Session: sess, Pane: "block:" + id}
	r.be.AddPane(ref, label, 7)
	r.be.SetStatus(ref, rc)
	r.be.SetScreen(ref, screen)
	return ref
}

func TestListAgents(t *testing.T) {
	r := newRig(t)
	r.deps.Queue, r.deps.Mail = r.queue, r.mail
	w := r.pane("aaaa1111", "CE-1", &backend.StatusRecord{App: "claude-code", State: "working", OwnerPID: 7}, screenFile(t, "claude_ready.vt"))
	r.pane("bbbb2222", "fake", rec("fake-orchestrator", "idle"), backend.Screen{})
	r.pane("cccc3333", "stale", &backend.StatusRecord{App: "claude-code", State: "blocked", OwnerPID: 99}, screenFile(t, "claude_ready.vt"))
	if _, err := r.queue.Add(context.Background(), w, newEntry("x")); err != nil {
		t.Fatal(err)
	}

	res := r.run("list-agents", "--json")
	agents := decode(t, res.out)["agents"].([]any)
	got := map[string]map[string]any{}
	for _, a := range agents {
		m := a.(map[string]any)
		got[m["label"].(string)] = m
	}
	if len(got) != 2 || got["CE-1"] == nil || got["stale"] == nil {
		t.Fatalf("without --all only adapted panes: %v", got)
	}
	if got["CE-1"]["state"] != "working" || got["CE-1"]["harness"] != "claude" || got["CE-1"]["queue"] != float64(1) || got["CE-1"]["unread"] != float64(0) {
		t.Errorf("%v", got["CE-1"])
	}
	if got["stale"]["state"] != "unknown" {
		t.Errorf("a record whose owner is gone reads unknown, got %v", got["stale"]["state"])
	}

	all := decode(t, r.run("list-agents", "--all", "--json").out)["agents"].([]any)
	if len(all) != 3 {
		t.Fatalf("--all: %v", all)
	}
}

func TestWaitForAgentState(t *testing.T) {
	r := newRig(t)
	ref := r.pane("aaaa1111", "worker", &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 7}, screenFile(t, "claude_ready.vt"))

	// Already there: returns at once.
	if res := r.run("wait-for", "agent-state", "-w", "worker", "--until", "idle,done", "--json"); res.err != nil || decode(t, res.out)["state"] != "idle" {
		t.Fatalf("%v %s", res.err, res.out)
	}

	// A tuios alias, reached after a change while waiting.
	go func() {
		for r.clock.Pending() == 0 {
			time.Sleep(time.Millisecond)
		}
		r.be.SetStatus(ref, &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: "permission", OwnerPID: 7})
	}()
	r.be.SetStatus(ref, &backend.StatusRecord{App: "claude-code", State: "working", OwnerPID: 7})
	res := r.run("wait-for", "agent-state", "-w", "worker", "--until", "needs_input", "--json")
	m := decode(t, res.out)
	if res.err != nil || m["state"] != "blocked" || m["kind"] != "permission" {
		t.Fatalf("%v %s", res.err, res.out)
	}

	// Timeout.
	r.be.SetStatus(ref, &backend.StatusRecord{App: "claude-code", State: "working", OwnerPID: 7})
	res = r.run("wait-for", "agent-state", "-w", "worker", "--until", "done", "--timeout", "2000")
	if exitCode(res.err) != cli.ExitTimeout {
		t.Fatalf("%v", res.err)
	}

	// Gone.
	if err := r.be.ClosePane(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if exitCode(r.run("wait-for", "agent-state", "-w", ref.Pane, "--until", "done").err) != cli.ExitFailed {
		t.Fatal("a pane that is gone exits 1")
	}
}

func TestPeekPrompt(t *testing.T) {
	r := newRig(t)
	r.pane("aaaa1111", "worker", &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: "permission", Msg: "trust this folder", OwnerPID: 7}, screenFile(t, "claude_trust.vt"))
	res := r.run("peek-prompt", "-w", "worker", "--json")
	m := decode(t, res.out)
	if m["waiting"] != true || m["kind"] != "permission" || !strings.Contains(res.out, "Yes, I trust this folder") {
		t.Fatalf("%s", res.out)
	}
	r.pane("bbbb2222", "idle-one", &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 7}, screenFile(t, "claude_ready.vt"))
	if res := r.run("peek-prompt", "-w", "idle-one"); !strings.HasPrefix(res.out, "not waiting") {
		t.Fatalf("%q", res.out)
	}
}

func TestPeekInputTellsSuggestionFromTyped(t *testing.T) {
	r := newRig(t)
	r.pane("aaaa1111", "ready", &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 7}, screenFile(t, "claude_ready.vt"))
	r.pane("cccc3333", "gen", &backend.StatusRecord{App: "fake-orchestrator", State: "idle", OwnerPID: 7}, screenFile(t, "omp_start.vt"))
	if m := decode(t, r.run("peek-input", "-w", "ready", "--json").out); m["typed"] != "" || !strings.HasPrefix(m["suggestion"].(string), "Try ") {
		t.Errorf("%v", m)
	}
	if exitCode(r.run("peek-input", "-w", "gen").err) != cli.ExitFailed {
		t.Error("a pane with no adapter has no input box")
	}
}

func TestCapturePaneAndClose(t *testing.T) {
	r := newRig(t)
	var closed []backend.PaneRef
	r.deps.OnClosed = func(_ context.Context, p backend.PaneRef) error { closed = append(closed, p); return nil }
	ref := r.pane("aaaa1111", "worker", rec("claude-code", "idle"), screenFile(t, "claude_trust.vt"))

	full := r.run("capture-pane", "-w", "worker").out
	last := r.run("capture-pane", "-w", "worker", "--lines", "2").out
	if !strings.Contains(full, "Accessing workspace:") || strings.Contains(last, "Accessing") || !strings.Contains(last, "Enter to confirm") {
		t.Fatalf("full:\n%s\nlast:\n%s", full, last)
	}

	if res := r.run("close-window", "-w", "worker"); res.err != nil {
		t.Fatal(res.err)
	}
	if len(closed) != 1 || closed[0] != ref {
		t.Fatalf("OnClosed %v", closed)
	}
	if exitCode(r.run("close-window", "-w", "worker").err) != cli.ExitFailed {
		t.Fatal("closing a pane that is gone fails")
	}
}

func newEntry(text string) core.Entry { return core.Entry{Text: text, QueuedAt: time.Now()} }

func TestStartAgentReportsAServerThatCannotBeAsked(t *testing.T) {
	r := newRig(t)
	r.be.SetSelfErr(errors.New("connection refused"))
	res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w")
	if res.err == nil || !strings.Contains(res.err.Error(), "connection refused") || strings.Contains(res.err.Error(), "--session") {
		t.Fatalf("a dead server is not 'not in a pane': %v", res.err)
	}
}

func TestWaitForAliasesComeFromTheAliasTable(t *testing.T) {
	r := newRig(t)
	r.cfg.States.NeverType = []string{"stuck", "broken", "gone"}
	r.cfg.States.ScreenBlocked = "stuck"
	r.cfg.States.Aliases = config.Aliases{NeedsInput: []string{"stuck", "gone"}, Errored: []string{"broken"}}
	r.deps.Config = r.cfg
	r.pane("aaaa1111", "w1", &backend.StatusRecord{App: "claude-code", State: "gone", OwnerPID: 7}, screenFile(t, "claude_ready.vt"))
	if res := r.run("wait-for", "agent-state", "-w", "w1", "--until", "needs_input", "--json"); res.err != nil || decode(t, res.out)["state"] != "gone" {
		t.Fatalf("one alias, several states: %v %s", res.err, res.out)
	}
}

func TestPeekPromptUsesTheConfiguredNeverTypeStates(t *testing.T) {
	r := newRig(t)
	r.cfg.States.NeverType = []string{"stuck"}
	r.cfg.States.ScreenBlocked = "stuck"
	r.deps.Config = r.cfg
	r.pane("aaaa1111", "w", &backend.StatusRecord{App: "claude-code", State: "stuck", Kind: "question", OwnerPID: 7}, screenFile(t, "claude_trust.vt"))
	if m := decode(t, r.run("peek-prompt", "-w", "w", "--json").out); m["waiting"] != true {
		t.Fatalf("%v", m)
	}
}

type withHistory struct {
	*scripted
	history backend.Screen
}

func (w withHistory) Scrollback(context.Context, backend.PaneRef) (backend.Screen, error) {
	return w.history, nil
}

func TestCapturePaneLinesReachesIntoScrollback(t *testing.T) {
	r := newRig(t)
	ref := r.pane("aaaa1111", "w", rec("claude-code", "idle"), rex.ParseVT("visible\r\n"))
	r.deps.Backend = withHistory{r.be, rex.ParseVT("old 1\r\nold 2\r\nvisible\r\n")}
	if out := r.run("capture-pane", "-w", ref.Pane).out; strings.TrimSpace(out) != "visible" {
		t.Fatalf("without --lines the visible rows only: %q", out)
	}
	if out := r.run("capture-pane", "-w", ref.Pane, "--lines", "2").out; !strings.Contains(out, "old 2") || strings.Contains(out, "old 1") {
		t.Fatalf("--lines 2 is the last two lines of history: %q", out)
	}
}

func TestStartAgentHandsItsRexAgentsEnvironmentToThePane(t *testing.T) {
	r := newRig(t)
	r.deps.Environ = func() []string {
		return []string{"HOME=/h", "REX_AGENTS_PATHS_STATE_DIR=/s", "REX_AGENTS_CONFIG=/c=d.toml", "XDG_STATE_HOME=/x"}
	}
	r.be.status, r.be.screen = rec("claude-code", "idle"), screenFile(t, "claude_ready.vt")
	if res := r.run("start-agent", "claude", "--name", "CE-1", "--cwd", "/w"); res.err != nil {
		t.Fatalf("%v\n%s", res.err, res.out)
	}
	got := r.be.created[0].Env
	if len(got) != 2 || got["REX_AGENTS_PATHS_STATE_DIR"] != "/s" || got["REX_AGENTS_CONFIG"] != "/c=d.toml" {
		t.Fatalf("env %v", got)
	}
}
