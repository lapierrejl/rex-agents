package agent

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
)

// Screens are recorded from real harnesses (backend/rex/testdata).
func screen(t *testing.T, name string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile("../backend/rex/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

func rec(state, kind string) *backend.StatusRecord {
	return &backend.StatusRecord{State: state, Kind: kind}
}

func registry(t *testing.T) *Registry {
	t.Helper()
	r, err := NewRegistry(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func adapter(t *testing.T, name string) *Adapter {
	t.Helper()
	a, ok := registry(t).ByName(name)
	if !ok {
		t.Fatalf("no adapter %s", name)
	}
	return a
}

func TestArgvReplacesConfiguredFlagsAndAddsNone(t *testing.T) {
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Flags = []string{"--model", "sonnet"}
	cfg.Agents["claude"] = c
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := r.ByName("claude")
	if got, want := a.Argv(), []string{"claude", "--model", "sonnet"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Argv() = %v, want %v", got, want)
	}
	for _, tc := range []struct {
		flags []string
		want  []string
	}{
		{[]string{"--permission-mode", "default"}, []string{"claude", "--permission-mode", "default"}},
		{nil, []string{"claude"}},
	} {
		if got := a.ArgvWith(tc.flags); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ArgvWith(%v) = %v, want %v", tc.flags, got, tc.want)
		}
	}
	omp, _ := r.ByName("omp")
	if got := omp.Argv(); !reflect.DeepEqual(got, []string{"omp"}) {
		t.Errorf("no configured flags must mean none, got %v", got)
	}
}

func TestReadinessOnRecordedScreens(t *testing.T) {
	for _, tc := range []struct {
		name, adapter, file string
		rec                 *backend.StatusRecord
		want                Readiness
	}{
		{"claude trust dialog", "claude", "claude_trust.vt", rec("blocked", "permission"), TrustPrompt},
		{"claude ready", "claude", "claude_ready.vt", rec("idle", ""), Ready},
		{"claude after turn", "claude", "claude_after_turn.vt", rec("done", ""), Ready},
		{"claude no record yet", "claude", "claude_ready.vt", nil, Starting},
		{"codex trust dialog", "codex", "codex_start.vt", rec("blocked", "permission"), TrustPrompt},
		{"omp ready", "omp", "omp_start.vt", rec("idle", ""), Ready},
		// The dialog text stays in scrollback after it is answered.
		{"answered trust dialog", "claude", "claude_trust.vt", rec("idle", ""), Ready},
		{"blocked on something else", "claude", "claude_ready.vt", rec("blocked", "question"), Starting},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := adapter(t, tc.adapter).Readiness(tc.rec, screen(t, tc.file)); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

// A first-run or logged-out Claude reports no record (measured with an empty
// CLAUDE_CONFIG_DIR), so the login screen is read off the screen. The screen
// text itself is hand-written.
func TestNotLoggedInIsReadOffTheScreenWhileNothingElseSaysOtherwise(t *testing.T) {
	s := rex.ParseVT("Welcome\r\nNot logged in · Run /login\r\n")
	a := adapter(t, "claude")
	for _, r := range []*backend.StatusRecord{nil, rec("blocked", "auth")} {
		if got := a.Readiness(r, s); got != NotLoggedIn {
			t.Errorf("%+v: got %s", r, got)
		}
		if got := a.State(r, s); got != "blocked" {
			t.Errorf("%+v: a login screen must read blocked, got %s", r, got)
		}
	}
	// The words still showing do not block a pane that reports it is working.
	for _, state := range []string{"idle", "working", "done"} {
		if got := a.Readiness(rec(state, ""), s); got == NotLoggedIn {
			t.Errorf("%s record with the words on screen read not_logged_in", state)
		}
		if got := a.State(rec(state, ""), s); got != core.State(state) {
			t.Errorf("%s record read %s", state, got)
		}
	}
}

func TestNeverTypeStatesComeFromConfig(t *testing.T) {
	cfg := config.Defaults()
	cfg.States.NeverType = []string{"error", "waiting"}
	cfg.States.ScreenBlocked = "waiting"
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := r.ByName("claude")
	trust := screen(t, "claude_trust.vt")
	if got := a.Readiness(rec("waiting", ""), trust); got != TrustPrompt {
		t.Errorf("a record in the configured state: %s", got)
	}
	if got := a.Readiness(rec("blocked", ""), trust); got == TrustPrompt {
		t.Error("blocked is not special once config says otherwise")
	}
	if got := a.State(nil, trust); got != "waiting" {
		t.Errorf("a screen rule reports states.screen_blocked, got %s", got)
	}
}

func TestPromptRegionIsBoundedByConfig(t *testing.T) {
	cfg := config.Defaults()
	cfg.Limits.PromptLines = 2
	r, _ := NewRegistry(cfg)
	a, _ := r.ByName("claude")
	if got := a.PromptRegion(screen(t, "claude_trust.vt")); len(got) != 2 || !strings.Contains(got[1], "Enter to confirm") {
		t.Fatalf("%q", got)
	}
}

// noRecordTrust is the claude adapter with no trust record rule, so its trust
// dialog is the one a pane with no record shows.
func noRecordTrust(t *testing.T, cfg config.Config) *Adapter {
	t.Helper()
	c := cfg.Agents["claude"]
	c.Dialogs.TrustRecordMsg = ""
	cfg.Agents["claude"] = c
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := r.ByName("claude")
	return a
}

func TestStateReadsRecordFirstAndScreenForWhatRecordsMiss(t *testing.T) {
	a := noRecordTrust(t, config.Defaults())
	if got := a.State(nil, screen(t, "claude_trust.vt")); got != "blocked" {
		t.Errorf("trust dialog with no record, got %s", got)
	}
	if got := a.State(nil, screen(t, "claude_ready.vt")); got != core.Unknown {
		t.Errorf("no record and no rule is unknown, got %s", got)
	}
	if got := a.State(rec("working", ""), screen(t, "claude_ready.vt")); got != "working" {
		t.Errorf("got %s", got)
	}
}

func TestClaudeInputBoxTellsSuggestionFromTypedText(t *testing.T) {
	a := adapter(t, "claude")
	for _, tc := range []struct {
		file, typed, suggestion string
	}{
		{"claude_ready.vt", "", `Try "how do I log an error?"`},
		{"claude_typed.vt", "half typed", ""},
		{"claude_after_turn.vt", "", ""},
	} {
		typed, sug, ok := a.InputBox(screen(t, tc.file))
		if !ok || typed != tc.typed || sug != tc.suggestion {
			t.Errorf("%s: typed %q suggestion %q ok %v", tc.file, typed, sug, ok)
		}
	}
	if _, _, ok := a.InputBox(screen(t, "claude_trust.vt")); ok {
		t.Error("the trust dialog has no input box")
	}
}

func TestInputBoxNeedsThePromptLineRule(t *testing.T) {
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Screen.PromptLine = ""
	cfg.Agents["claude"] = c
	r, _ := NewRegistry(cfg)
	a, _ := r.ByName("claude")
	if _, _, ok := a.InputBox(screen(t, "claude_ready.vt")); ok {
		t.Error("with no prompt_line there is no input box to read")
	}
}

func TestPromptRegionOfTheTrustDialog(t *testing.T) {
	got := strings.Join(adapter(t, "claude").PromptRegion(screen(t, "claude_trust.vt")), "\n")
	for _, want := range []string{"Accessing workspace:", "Yes, I trust this folder", "No, exit"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "──────────") {
		t.Error("the rule above the dialog is not part of it")
	}
	if code := strings.Join(adapter(t, "codex").PromptRegion(screen(t, "codex_start.vt")), "\n"); !strings.Contains(code, "Trust and continue") {
		t.Errorf("codex region:\n%s", code)
	}
}

// Shapes follow each harness's docs: Claude code.claude.com/docs/en/hooks,
// Codex developers.openai.com/codex/hooks.
func TestHookOutputShape(t *testing.T) {
	for _, n := range []string{"claude", "codex"} {
		for _, ev := range []string{"UserPromptSubmit", "PostToolUse"} {
			out, err := adapter(t, n).HookOutput(ev, "You have 1 unread message")
			if err != nil {
				t.Fatalf("%s %s: %v", n, ev, err)
			}
			var got map[string]map[string]string
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]map[string]string{"hookSpecificOutput": {"hookEventName": ev, "additionalContext": "You have 1 unread message"}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s %s: %s", n, ev, out)
			}
		}
		if _, err := adapter(t, n).HookOutput("Stop", "x"); !errors.Is(err, ErrHookEvent) {
			t.Errorf("%s Stop: %v", n, err)
		}
	}
	if _, err := adapter(t, "omp").HookOutput("UserPromptSubmit", "x"); !errors.Is(err, ErrNoHook) {
		t.Errorf("omp: %v", err)
	}
}

func TestRegistryFallsBackToGeneric(t *testing.T) {
	r := registry(t)
	if a, adapted := r.ForApp("claude-code"); !adapted || a.Name() != "claude" {
		t.Errorf("%v %v", a.Name(), adapted)
	}
	a, adapted := r.ForApp("some-fake-orchestrator")
	if adapted || a.Name() != GenericName {
		t.Errorf("%v %v", a.Name(), adapted)
	}
	if got := a.State(rec("idle", ""), backend.Screen{}); got != "idle" {
		t.Errorf("generic reads the record as reported, got %s", got)
	}
	if got := a.State(nil, backend.Screen{}); got != core.Unknown {
		t.Errorf("generic with no record is unknown, got %s", got)
	}
	if _, _, ok := a.InputBox(backend.Screen{}); ok {
		t.Error("generic has no input box")
	}
	if _, err := a.HookOutput("UserPromptSubmit", "x"); !errors.Is(err, ErrNoHook) {
		t.Error(err)
	}
}

func TestAdaptersTakeSubmitDelayFromTimingConfig(t *testing.T) {
	cfg := config.Defaults()
	cfg.Timing.SubmitDelay = config.Duration(123 * time.Millisecond)
	for n, a := range cfg.Agents {
		a.SubmitDelay = nil
		cfg.Agents[n] = a
	}
	r, _ := NewRegistry(cfg)
	for _, n := range r.Names() {
		a, _ := r.ByName(n)
		if a.SubmitDelay() != 123*time.Millisecond {
			t.Errorf("%s: %v", n, a.SubmitDelay())
		}
	}
	if g, _ := r.ForApp("x"); g.SubmitDelay() != 123*time.Millisecond {
		t.Error("generic")
	}
}

func ptr[T any](v T) *T { return &v }

func TestAnAgentsOwnSubmitDelayWinsOverTiming(t *testing.T) {
	cfg := config.Defaults()
	claude := cfg.Agents["claude"]
	claude.SubmitDelay = ptr(config.Duration(0))
	cfg.Agents["claude"] = claude
	codex := cfg.Agents["codex"]
	codex.SubmitDelay = ptr(config.Duration(3 * time.Second))
	cfg.Agents["codex"] = codex
	r, _ := NewRegistry(cfg)
	for n, want := range map[string]time.Duration{"claude": 0, "codex": 3 * time.Second, "omp": 500 * time.Millisecond} {
		a, _ := r.ByName(n)
		if a.SubmitDelay() != want {
			t.Errorf("%s: %v, want %v", n, a.SubmitDelay(), want)
		}
	}
}

func TestBuiltInSubmitDelays(t *testing.T) {
	r, _ := NewRegistry(config.Defaults())
	for n, want := range map[string]time.Duration{"codex": 2 * time.Second, "claude": 500 * time.Millisecond} {
		a, _ := r.ByName(n)
		if a.SubmitDelay() != want {
			t.Errorf("%s: %v, want %v", n, a.SubmitDelay(), want)
		}
	}
}

func TestRegistryRefusesAHarnessWithNoAdapter(t *testing.T) {
	cfg := config.Defaults()
	cfg.Agents["cursor"] = config.Agent{App: "cursor", Command: []string{"cursor"}}
	if _, err := NewRegistry(cfg); err == nil || !strings.Contains(err.Error(), "agents.cursor") {
		t.Fatalf("%v", err)
	}
}

func TestAnIgnoredAgentSectionLeavesTheOthersUsable(t *testing.T) {
	file := "[agents.devin]\napp = \"devin\"\n[agents.claude]\nflags = [\"--x\"]\n"
	cfg, err := config.Load(config.Env{
		Lookup: func(k string) (string, bool) {
			if k == "REX_AGENTS_CONFIG" {
				return "/c.toml", true
			}
			return "", false
		},
		ReadFile: func(string) ([]byte, error) { return []byte(file), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Names(); !reflect.DeepEqual(got, []string{"claude", "codex", "omp"}) {
		t.Fatalf("names = %q", got)
	}
}
