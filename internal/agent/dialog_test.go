package agent

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// Dialog screens are recorded from the real harnesses (testdata/*.vt, with the
// pane's status beside them) in fresh folders.
func dialog(t *testing.T, name string) (backend.Screen, *backend.StatusRecord) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".vt")
	if err != nil {
		t.Fatal(err)
	}
	var rec *backend.StatusRecord
	if sb, err := os.ReadFile("testdata/" + name + "_status.json"); err == nil {
		var r struct {
			Records []struct{ ID, State, Kind, App, Msg string }
		}
		if err := json.Unmarshal(sb, &r); err != nil {
			t.Fatalf("%s status: %v", name, err)
		}
		if len(r.Records) > 0 {
			x := r.Records[0]
			rec = &backend.StatusRecord{ID: x.ID, State: x.State, Kind: x.Kind, App: x.App, Msg: x.Msg}
		}
	}
	return rex.ParseVT(string(b)), rec
}

func accepting(t *testing.T, name string) *Adapter {
	t.Helper()
	cfg := config.Defaults()
	a := cfg.Agents[name]
	a.Dialogs.Trust = config.TrustAccept
	cfg.Agents[name] = a
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ad, _ := r.ByName(name)
	return ad
}

func TestTrustOnlyOnTheTrustScreenAndOnlyWhenConfigured(t *testing.T) {
	for _, tc := range []struct {
		agent, fixture string
		want           []string
	}{
		{"claude", "claude_trust", []string{"down", "enter"}},
		{"codex", "codex_trust", []string{"1", "enter"}},
	} {
		s, rec := dialog(t, tc.fixture)
		got, ok := accepting(t, tc.agent).Trust(rec, s)
		if !ok || !reflect.DeepEqual(got.Keys, tc.want) {
			t.Errorf("%s: accepting Trust = %v %v, want %v", tc.agent, got, ok, tc.want)
		}
		if _, ok := adapter(t, tc.agent).Trust(rec, s); ok {
			t.Errorf("%s: no policy configured, but Trust accepted", tc.agent)
		}
	}
}

// withTrustTextAbove puts the trust dialog's words above a screen, as a
// conversation about rex-agents shows them above a permission prompt.
func withTrustTextAbove(s backend.Screen, text string) backend.Screen {
	var line backend.Line
	for _, r := range text {
		line = append(line, backend.Cell{Rune: r})
	}
	return backend.Screen{Lines: append([]backend.Line{line}, s.Lines...)}
}

func TestTrustIsNeverReadOffAPermissionPrompt(t *testing.T) {
	for _, tc := range []struct {
		agent, fixture, text string
	}{
		{"claude", "claude_permission", "I trust this folder"},
		{"claude", "claude_permission2", "I trust this folder"},
		{"codex", "codex_permission", "Trust this folder?"},
	} {
		s, rec := dialog(t, tc.fixture)
		a := accepting(t, tc.agent)
		if _, ok := a.Trust(rec, s); ok {
			t.Errorf("%s: the bare permission prompt is not a trust dialog", tc.fixture)
		}
		mutated := withTrustTextAbove(s, "  "+tc.text)
		if d, ok := a.Trust(rec, mutated); ok {
			t.Errorf("%s: trust words above a permission prompt were read as the dialog: %v", tc.fixture, d.Keys)
		}
		// Even if the words sit in the dialog's region, the record says it is not trust.
		inRegion := backend.Screen{Lines: append(append([]backend.Line(nil), s.Lines...), withTrustTextAbove(backend.Screen{}, tc.text).Lines...)}
		if d, ok := a.Trust(rec, inRegion); ok {
			t.Errorf("%s: the record does not identify trust, yet %v", tc.fixture, d.Keys)
		}
	}
	// A record that says trust, on a screen that has no trust text in the dialog's region.
	s, rec := dialog(t, "claude_trust")
	if _, ok := accepting(t, "claude").Trust(rec, withTrustTextAbove(backend.Screen{}, "something else")); ok {
		t.Error("an unrelated screen read as the trust dialog")
	}
	if _, ok := accepting(t, "claude").Trust(&backend.StatusRecord{State: "working"}, s); ok {
		t.Error("a working pane must not be answered")
	}
	// With no record rule, the trust dialog is the one shown with no record;
	// a record of any kind is not it.
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Dialogs.Trust = config.TrustAccept
	cfg.Agents["claude"] = c
	noRule := noRecordTrust(t, cfg)
	if _, ok := noRule.Trust(nil, s); !ok {
		t.Error("with no record rule, a pane with no record on the trust dialog is on it")
	}
	if _, ok := noRule.Trust(rec, s); ok {
		t.Error("with no record rule, a pane with a record is not on the trust dialog")
	}
}

func TestTrustIDChangesWithTheDialog(t *testing.T) {
	s, rec := dialog(t, "claude_trust")
	a := accepting(t, "claude")
	d1, _ := a.Trust(rec, s)
	d2, _ := a.Trust(rec, s)
	if d1.ID == "" || d1.ID != d2.ID {
		t.Fatalf("ids %q %q", d1.ID, d2.ID)
	}
	other := backend.Screen{Lines: append([]backend.Line(nil), s.Lines...)}
	other.Lines[3] = append(backend.Line(nil), other.Lines[3]...)
	other.Lines[3] = append(other.Lines[3], backend.Cell{Rune: 'x'})
	if d3, ok := a.Trust(rec, other); ok && d3.ID == d1.ID {
		t.Error("a different dialog got the same id")
	}
}

func TestPromptParsesTheRecordedPermissionPrompt(t *testing.T) {
	s, _ := dialog(t, "claude_permission")
	p, ok := adapter(t, "claude").Prompt(nil, s)
	if !ok {
		t.Fatal("permission prompt not recognised")
	}
	want := []string{"Yes", "Yes, and always allow access to", "Yes, and switch to auto mode", "No"}
	if len(p.Options) != 4 {
		t.Fatalf("options = %+v", p.Options)
	}
	for i, o := range p.Options {
		if o.N != i+1 {
			t.Errorf("option %d numbered %d", i, o.N)
		}
		if len(o.Label) < len(want[i]) || o.Label[:len(want[i])] != want[i] {
			t.Errorf("option %d label %q, want prefix %q", i+1, o.Label, want[i])
		}
	}
	keys, err := adapter(t, "claude").AnswerKeys(p, 4)
	if err != nil || !reflect.DeepEqual(keys, []string{"4"}) {
		t.Errorf("AnswerKeys(4) = %v, %v", keys, err)
	}
	if _, err := adapter(t, "claude").AnswerKeys(p, 5); err == nil {
		t.Error("an option the prompt lacks must be refused")
	}
}

func TestAnswerKeysSendsOneKeyPerDigit(t *testing.T) {
	a := adapter(t, "claude")
	p := Prompt{Options: []Option{{N: 1}, {N: 12}}}
	if got, err := a.AnswerKeys(p, 12); err != nil || !reflect.DeepEqual(got, []string{"1", "2"}) {
		t.Errorf("AnswerKeys(12) = %v, %v", got, err)
	}
	// A key that holds the number among other text has no meaning for 12.
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Dialogs.OptionKeys = []string{"ctrl+" + config.OptionN}
	cfg.Agents["claude"] = c
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := r.ByName("claude")
	if _, err := b.AnswerKeys(p, 12); err == nil {
		t.Error("a multi-digit number in a composite key must be refused")
	}
	if got, err := b.AnswerKeys(p, 1); err != nil || !reflect.DeepEqual(got, []string{"ctrl+1"}) {
		t.Errorf("AnswerKeys(1) = %v, %v", got, err)
	}
}

func TestPromptIDIgnoresTheCursorButNotTheCommand(t *testing.T) {
	s, _ := dialog(t, "claude_permission")
	a := adapter(t, "claude")
	p, _ := a.Prompt(nil, s)
	moved := backend.Screen{Lines: append([]backend.Line(nil), s.Lines...)}
	for i, l := range moved.Lines {
		if len(l) > 2 && l[1].Rune == '❯' {
			c := append(backend.Line(nil), l...)
			c[1].Rune = ' '
			moved.Lines[i] = c
		}
	}
	if q, _ := a.Prompt(nil, moved); q.ID != p.ID {
		t.Errorf("moving the cursor changed the id: %s vs %s", p.ID, q.ID)
	}
	changed := backend.Screen{Lines: append([]backend.Line(nil), s.Lines...)}
	for i, l := range changed.Lines {
		if strings.HasPrefix(l.String(), " touch ") {
			c := append(backend.Line(nil), l...)
			c[len(c)-1].Rune = 'X'
			changed.Lines[i] = c
		}
	}
	if q, _ := a.Prompt(nil, changed); q.ID == p.ID {
		t.Error("a different command must give a different id")
	}
}

func TestPromptIDIgnoresACountdownOnlyWhileTheRecordStands(t *testing.T) {
	s, _ := dialog(t, "claude_permission")
	a := adapter(t, "claude")
	// id of the prompt with the clock at left, the sentence wrapped as a
	// narrow pane wraps it.
	id := func(rec *backend.StatusRecord, left string) string {
		t.Helper()
		at := regionStart(s)
		lines := append([]backend.Line(nil), s.Lines[:at]...)
		lines = append(lines, rex.ParseVT(" Claude Code will automatically\r\n block this request in "+left+", to avoid holding").Lines...)
		p, ok := a.Prompt(rec, backend.Screen{Lines: append(lines, s.Lines[at:]...)})
		if !ok {
			t.Fatal("no prompt read")
		}
		return p.ID
	}
	at := time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC)
	first, next := &backend.StatusRecord{UpdatedAt: at}, &backend.StatusRecord{UpdatedAt: at.Add(time.Millisecond)}
	if id(first, "1:38") != id(first, "0:09") {
		t.Error("the countdown changed the id")
	}
	if id(first, "1:38") == id(next, "1:38") {
		t.Error("a new record must give a new id: the command may differ where the screen cuts it off")
	}
	if id(nil, "1:38") == id(nil, "0:09") {
		t.Error("with no record to tell prompts apart, the countdown must stay in the id")
	}

	codex, _ := dialog(t, "codex_permission")
	p, ok := adapter(t, "codex").Prompt(first, codex)
	q, _ := adapter(t, "codex").Prompt(next, codex)
	if !ok || p.ID != q.ID {
		t.Error("an agent with no countdown must not depend on the record's time")
	}
}

func TestPromptRecognisesOtherNumberedDialogsAndNothingElse(t *testing.T) {
	for _, tc := range []struct{ agent, fixture string }{{"codex", "codex_trust"}} {
		s, _ := dialog(t, tc.fixture)
		p, ok := adapter(t, tc.agent).Prompt(nil, s)
		if !ok || len(p.Options) != 2 || p.Options[0].N != 1 {
			t.Errorf("%s: %+v %v", tc.agent, p, ok)
		}
	}
	// Claude's trust dialog is unnumbered: there is nothing to choose by number.
	s, _ := dialog(t, "claude_trust")
	if _, ok := adapter(t, "claude").Prompt(nil, s); ok {
		t.Error("the unnumbered trust dialog must not parse as options")
	}
	ready := screen(t, "claude_ready.vt")
	if _, ok := adapter(t, "claude").Prompt(nil, ready); ok {
		t.Error("an idle screen must not parse as a prompt")
	}
	if _, ok := adapter(t, "omp").Prompt(nil, ready); ok {
		t.Error("an adapter with no option_line reads no prompt")
	}
}

func screenFixture(t *testing.T, path string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

func TestOptionLabelsAreOneLineWithoutAContinuationRule(t *testing.T) {
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Screen.OptionContinue = ""
	cfg.Agents["claude"] = c
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := r.ByName("claude")
	s, _ := dialog(t, "claude_permission")
	p, ok := a.Prompt(nil, s)
	if !ok || p.Options[1].Label != "Yes, and always allow access to" {
		t.Fatalf("%+v", p.Options)
	}
	with, _ := adapter(t, "claude").Prompt(nil, s)
	if with.Options[1].Label == p.Options[1].Label {
		t.Error("the continuation rule joined nothing")
	}
}

// The input-box screens are recorded from real panes: the harness at rest with
// its placeholder showing, then with "half typed" typed and not sent.
func TestInputBoxTellsPlaceholderFromTypedText(t *testing.T) {
	for _, tc := range []struct {
		agent, placeholder string
	}{
		{"codex", "Ask Codex to do anything"},
		{"omp", "to change thinking effort"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			a := adapter(t, tc.agent)
			typed, sugg, ok := a.InputBox(screenFixture(t, "testdata/"+tc.agent+"_input_placeholder.vt"))
			if !ok || typed != "" || !strings.Contains(sugg, tc.placeholder) {
				t.Errorf("placeholder: typed %q suggestion %q ok %v", typed, sugg, ok)
			}
			typed, _, ok = a.InputBox(screenFixture(t, "testdata/"+tc.agent+"_input_typed.vt"))
			if !ok || typed != "half typed" {
				t.Errorf("typed text: typed %q ok %v", typed, ok)
			}
		})
	}
}

func TestInputBoxTypedTextOfAnyUnlistedColourBlocks(t *testing.T) {
	raw, err := os.ReadFile("testdata/omp_input_typed.vt")
	if err != nil {
		t.Fatal(err)
	}
	a := adapter(t, "omp")
	typedColour := "\x1b[38;2;229;229;231m"
	if !strings.Contains(string(raw), typedColour) {
		t.Fatal("the fixture no longer draws typed text in the recorded colour")
	}
	for name, sgr := range map[string]string{
		"256-colour theme": "\x1b[38;5;254m", "default colour": "\x1b[39m", "light theme": "\x1b[38;2;20;20;20m", "plain colour": "\x1b[37m",
	} {
		t.Run(name, func(t *testing.T) {
			s := rex.ParseVT(strings.ReplaceAll(string(raw), typedColour, sgr))
			if typed, _, ok := a.InputBox(s); !ok || typed != "half typed" {
				t.Errorf("typed %q ok %v: typed text in a colour that was not recorded must still read as typed", typed, ok)
			}
		})
	}
	// The recorded greys are the placeholder: ghost text after the typed text is a suggestion.
	typed, sugg, ok := a.InputBox(screenFixture(t, "testdata/omp_input_typed.vt"))
	if !ok || typed != "half typed" || sugg != "ef" {
		t.Errorf("typed %q suggestion %q ok %v", typed, sugg, ok)
	}
	// A command being typed reads in full, whatever colour its tail has.
	cmd := strings.ReplaceAll(strings.ReplaceAll(string(raw), "half typed", "/model foo"), "\x1b[38;2;107;114;128mef", "\x1b[38;5;240mef")
	if typed, _, _ := a.InputBox(rex.ParseVT(cmd)); !strings.HasPrefix(typed, "/model foo") {
		t.Errorf("typed %q", typed)
	}
}

// A draft can start on its second line: the prompt line is empty and the text
// sits on an indented line below it. Recorded by pressing shift+enter first.
func TestInputBoxReadsADraftWhoseFirstLineIsEmpty(t *testing.T) {
	for _, name := range []string{"claude", "codex", "omp"} {
		t.Run(name, func(t *testing.T) {
			typed, _, ok := adapter(t, name).InputBox(screenFixture(t, "testdata/"+name+"_input_firstempty.vt"))
			if !ok || typed != "second only" {
				t.Errorf("typed %q ok %v", typed, ok)
			}
		})
	}
	typed, _, ok := adapter(t, "omp").InputBox(screenFixture(t, "testdata/omp_input_multiline.vt"))
	if !ok || typed != "line one\nline two" {
		t.Errorf("omp multi-line: typed %q ok %v", typed, ok)
	}
}

func TestInputBoxNeedsARuleToTellTheTwoApart(t *testing.T) {
	cfg := config.Defaults()
	o := cfg.Agents["omp"]
	o.Screen.PlaceholderColors = nil
	cfg.Agents["omp"] = o
	r, err := NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	omp, _ := r.ByName("omp")
	if _, _, ok := omp.InputBox(screenFixture(t, "testdata/omp_input_typed.vt")); ok {
		t.Error("omp: with no colour rule there is no input box to read")
	}
	// faint_input is config, not code: switched off, Codex's faint placeholder reads as typed.
	c := cfg.Agents["codex"]
	c.Screen.FaintInput = false
	cfg.Agents["codex"] = c
	r, _ = NewRegistry(cfg)
	a, _ := r.ByName("codex")
	if _, _, ok := a.InputBox(screenFixture(t, "testdata/codex_input_placeholder.vt")); ok {
		t.Error("codex with faint_input off has no input box rule")
	}
}
