// Package agent holds one adapter per harness. Almost everything an adapter
// knows comes from config (command, flags, screen rules); code is only for
// what config cannot say.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
)

type Readiness int

const (
	Starting Readiness = iota
	Ready
	NotLoggedIn
	TrustPrompt
)

func (r Readiness) String() string {
	return [...]string{"starting", "ready", "not_logged_in", "trust_prompt"}[r]
}

var (
	// ErrNoHook: the harness has no in-turn hook, so it is woken at rest only.
	ErrNoHook = errors.New("this harness has no in-turn hook")
	// ErrHookEvent: the harness cannot add context on this event.
	ErrHookEvent = errors.New("this harness cannot add context on that event")
)

// Settings are the values every adapter takes from config.
type Settings struct {
	SubmitDelay time.Duration
	// NeverType is states.never_type; ScreenBlocked is the state a screen rule
	// that finds a trust or login screen reports, since the record cannot say.
	NeverType     []core.State
	ScreenBlocked core.State
	// PromptLines is limits.prompt_lines: what peek-prompt prints at most.
	PromptLines int
}

func settings(cfg config.Config) Settings {
	s := Settings{SubmitDelay: cfg.Timing.SubmitDelay.Std(), PromptLines: cfg.Limits.PromptLines, ScreenBlocked: core.State(cfg.States.ScreenBlocked)}
	for _, n := range cfg.States.NeverType {
		s.NeverType = append(s.NeverType, core.State(n))
	}
	return s
}

// Adapter reads one harness's panes and drives its dialogs. Everything it
// knows comes from config; the harnesses differ only in that.
type Adapter struct {
	name, app      string
	command, flags []string
	Settings

	screens config.Screens
	dialogs config.Dialogs
	// faintInput and placeholderColors are screen.faint_input and
	// screen.placeholder_colors.
	faintInput        bool
	placeholderColors []string
	// trustMsg and trustID are the record rules of the trust dialog.
	trustMsg, trustID *regexp.Regexp

	// hookEvents are the events the harness lets a hook add context on; none
	// means it has no hook.
	hookEvents []string
	turnEnd    []string
	// interruptKey is interrupt_key: "" when the agent cannot be interrupted.
	interruptKey string
	// clearInputKeys is clear_input_keys: empty when the box is never cleared.
	clearInputKeys []string
}

func build(name string, a config.Agent, set Settings, hooks []string) (*Adapter, error) {
	screens, err := a.Screens(name)
	if err != nil {
		return nil, err
	}
	trustMsg, trustID, err := a.TrustRecord(name)
	if err != nil {
		return nil, err
	}
	if a.SubmitDelay != nil {
		set.SubmitDelay = a.SubmitDelay.Std()
	}
	return &Adapter{
		trustMsg: trustMsg, trustID: trustID, faintInput: a.Screen.FaintInput, placeholderColors: a.Screen.PlaceholderColors,
		name: name, app: a.App, command: a.Command, flags: a.Flags, Settings: set,
		screens: screens, dialogs: a.Dialogs, hookEvents: hooks, turnEnd: a.Hooks.TurnEnd,
		interruptKey: a.InterruptKey, clearInputKeys: a.ClearInputKeys,
	}, nil
}

func (h *Adapter) neverType(state string) bool {
	for _, s := range h.NeverType {
		if string(s) == state {
			return true
		}
	}
	return false
}

func (h *Adapter) Name() string { return h.name }

// App is the OSC 7501 app name the harness reports.
func (h *Adapter) App() string { return h.app }

// Argv is the command and the configured flags. It adds no flag of its own.
func (h *Adapter) Argv() []string { return h.ArgvWith(h.flags) }

// ArgvWith is the command and flags, in place of the configured ones.
func (h *Adapter) ArgvWith(flags []string) []string {
	return append(append([]string(nil), h.command...), flags...)
}

func (h *Adapter) SubmitDelay() time.Duration { return h.Settings.SubmitDelay }

// InterruptKey is the Rex key that stops the agent's turn; ok is false when
// none is configured.
func (h *Adapter) InterruptKey() (key string, ok bool) { return h.interruptKey, h.interruptKey != "" }

// ClearInputKeys are the Rex keys that empty the input box at rest; ok is
// false when none are configured.
func (h *Adapter) ClearInputKeys() (keys []string, ok bool) {
	return h.clearInputKeys, len(h.clearInputKeys) > 0
}

// screenBlocked reports a trust or login screen. Both rules count only while
// the record is missing or in a never-type state: the capture is the visible
// rows, but a screen rule is a text match, and a pane that has moved on to a
// working state must not read as blocked because a dialog's words are
// still showing.
func (h *Adapter) screenBlocked(rec *backend.StatusRecord, s backend.Screen) Readiness {
	if rec != nil && !h.neverType(rec.State) {
		return Starting
	}
	text := s.Text()
	if h.screens.NotLoggedIn != nil && h.screens.NotLoggedIn.MatchString(text) {
		return NotLoggedIn
	}
	if h.screens.TrustPrompt != nil && h.screens.TrustPrompt.MatchString(text) {
		return TrustPrompt
	}
	return Starting
}

func (h *Adapter) Readiness(rec *backend.StatusRecord, s backend.Screen) Readiness {
	if r := h.screenBlocked(rec, s); r != Starting {
		return r
	}
	if rec != nil && !h.neverType(rec.State) {
		return Ready
	}
	return Starting
}

// State reads the record first and the screen for what records miss.
func (h *Adapter) State(rec *backend.StatusRecord, s backend.Screen) core.State {
	if h.screenBlocked(rec, s) != Starting {
		return h.ScreenBlocked
	}
	if rec == nil {
		return core.Unknown
	}
	return core.State(rec.State)
}

// HasInputBox reports whether the config says how to read the input box:
// prompt_line, and faint_input or placeholder_colors.
func (h *Adapter) HasInputBox() bool {
	return h.screens.PromptLine != nil && (h.faintInput || len(h.placeholderColors) > 0)
}

// InputBox reads the last line that matches screens.prompt_line, and the
// lines directly below it that screens.input_continue matches (a draft whose
// first line is empty has its text there), and tells typed text from the
// harness's suggestion or placeholder. Fail safe: only faint cells (when
// faint_input) and cells in a listed placeholder colour are not typed text,
// so anything else, including a colour from another theme, reads as typed and
// holds delivery. ok is false when no line matches or HasInputBox is false.
func (h *Adapter) InputBox(s backend.Screen) (string, string, bool) {
	sc := h.screens
	colours := h.placeholderColors
	if !h.HasInputBox() {
		return "", "", false
	}
	suggestion := func(c backend.Cell) bool {
		if c.Dim && h.faintInput {
			return true
		}
		for _, p := range colours {
			if c.Fg == p {
				return true
			}
		}
		return false
	}
	for i := len(s.Lines) - 1; i >= 0; i-- {
		line := s.Lines[i]
		// The screen parser trims trailing blanks, which an empty prompt
		// line "❯ " would lose, so the rule is matched against a padded line.
		prefix := sc.PromptLine.FindString(line.String() + " ")
		if prefix == "" {
			continue
		}
		lead := strings.TrimRight(prefix, " ")
		typed := strings.TrimSpace(strings.TrimPrefix(line.Pick(func(c backend.Cell) bool { return !suggestion(c) }), lead))
		sugg := strings.TrimSpace(strings.TrimPrefix(line.Pick(suggestion), lead))
		for j := i + 1; sc.InputContinue != nil && j < len(s.Lines) && sc.InputContinue.MatchString(s.Lines[j].String()); j++ {
			typed = strings.TrimSpace(typed + "\n" + strings.TrimSpace(s.Lines[j].Pick(func(c backend.Cell) bool { return !suggestion(c) })))
			sugg = strings.TrimSpace(sugg + "\n" + strings.TrimSpace(s.Lines[j].Pick(suggestion)))
		}
		return typed, sugg, true
	}
	return "", "", false
}

func isRule(l backend.Line) bool {
	n := 0
	for _, c := range l {
		if c.Rune == '─' {
			n++
		}
	}
	return n >= 10 && n*2 >= len(l)
}

// PromptRegion is the non-blank lines below the last horizontal rule, or all
// of the screen when it draws none.
func (h *Adapter) PromptRegion(s backend.Screen) []string {
	out := regionLines(s, regionStart(s))
	if len(out) > h.PromptLines {
		out = out[len(out)-h.PromptLines:]
	}
	return out
}

// regionStart is the line after the last horizontal rule that is not the
// screen's last line, or 0 when it draws none.
func regionStart(s backend.Screen) int {
	for i := len(s.Lines) - 1; i >= 0; i-- {
		if isRule(s.Lines[i]) && i < len(s.Lines)-1 {
			return i + 1
		}
	}
	return 0
}

func regionLines(s backend.Screen, start int) []string {
	var out []string
	for _, l := range s.Lines[start:] {
		if t := strings.TrimRight(l.String(), " "); strings.TrimSpace(t) != "" {
			out = append(out, t)
		}
	}
	return out
}

// HookOutput is the harness's "add context" JSON for an in-turn hook.
func (h *Adapter) HookOutput(event, notice string) ([]byte, error) {
	if len(h.hookEvents) == 0 {
		return nil, ErrNoHook
	}
	for _, e := range h.hookEvents {
		if e == event {
			return json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
				"hookEventName": event, "additionalContext": notice,
			}})
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrHookEvent, event)
}

// EndsTurn reports whether a hook event is one the config says ends the
// harness's turn; any other hook event starts one.
func (h *Adapter) EndsTurn(event string) bool { return slices.Contains(h.turnEnd, event) }
