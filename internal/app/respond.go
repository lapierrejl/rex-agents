package app

import (
	"context"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
)

// RefusalKind is why Respond or Interrupt pressed nothing.
type RefusalKind int

const (
	// NoAdapter: no adapter reads the program in the pane.
	NoAdapter RefusalKind = iota + 1
	// NotWaiting: the pane is not in a never-type state.
	NotWaiting
	// NoPrompt: the adapter reads no prompt on the screen.
	NoPrompt
	// OtherPrompt: the screen shows a prompt other than the one asked for.
	OtherPrompt
	// NoOption: the adapter cannot turn the option into keys.
	NoOption
	// PromptChanged: the prompt changed between the check and the first key.
	PromptChanged
	// NotWorking: the pane is not in a working state.
	NotWorking
	// NoInterruptKey: the agent has no interrupt_key.
	NoInterruptKey
	// StoppedWorking: the pane left its working state between the check and
	// the key.
	StoppedWorking
)

// Refusal is Respond or Interrupt declining to press anything.
type Refusal struct {
	Kind RefusalKind
	// State is the pane's state, for NotWaiting, NotWorking and
	// StoppedWorking.
	State core.State
	// Harness is the agent's adapter, for NoInterruptKey.
	Harness string
	// Want and Shown are the prompt asked for and the one on screen, for
	// OtherPrompt.
	Want, Shown string
	// Err is the adapter's reason, for NoOption.
	Err error
}

func (r *Refusal) Error() string {
	switch r.Kind {
	case NoAdapter:
		return "no adapter for the program in this pane"
	case NotWaiting:
		return fmt.Sprintf("the agent is not waiting (%s)", r.State)
	case NoPrompt:
		return "the pane shows no prompt this adapter recognises"
	case OtherPrompt:
		return fmt.Sprintf("the pane is no longer on prompt %s (it shows %s): run peek-prompt again", r.Want, r.Shown)
	case NoOption:
		return r.Err.Error()
	case PromptChanged:
		return "the prompt changed while the keys were being chosen"
	case NotWorking:
		return fmt.Sprintf("the agent is not working (%s)", r.State)
	case NoInterruptKey:
		return fmt.Sprintf("agents.%s has no interrupt_key, so it cannot be interrupted", r.Harness)
	case StoppedWorking:
		return fmt.Sprintf("the agent stopped working before the key was pressed (%s)", r.State)
	}
	return fmt.Sprintf("refused (%d)", r.Kind)
}

func (r *Refusal) Unwrap() error { return r.Err }

// waiting reports whether a pane is waiting on a person: in a state nothing
// may be typed in.
func waiting(rules core.Rules, ps PaneState) bool { return rules.IsNeverType(ps.State) }

// PromptView is what a pane shows of the prompt it waits on. Lines and
// Prompt are read only when Waiting; Prompt is nil when the adapter reads no
// prompt there.
type PromptView struct {
	PaneState
	Waiting bool
	Lines   []string
	Prompt  *agent.Prompt
}

// PeekPrompt reads the prompt a pane is waiting on, pressing nothing.
func PeekPrompt(ctx context.Context, reader PaneReader, rules core.Rules, ref backend.PaneRef) (PromptView, error) {
	ps, err := reader.Inspect(ctx, ref)
	if err != nil {
		return PromptView{}, err
	}
	return viewPrompt(rules, ps), nil
}

func viewPrompt(rules core.Rules, ps PaneState) PromptView {
	v := PromptView{PaneState: ps, Waiting: waiting(rules, ps)}
	if v.Waiting {
		v.Lines = ps.Adapter.PromptRegion(ps.Screen)
		if p, ok := ps.Adapter.Prompt(ps.Rec, ps.Screen); ok {
			v.Prompt = &p
		}
	}
	return v
}

// Responder chooses an option of the prompt a pane waits on, on a person's
// choice.
type Responder struct {
	Backend  backend.Backend
	Adapters *agent.Registry
	Rules    core.Rules
	// Dialogs holds the pane's dialog lock while keys are chosen and sent.
	Dialogs *Dialogs
	// Reader reads the pane.
	Reader PaneReader
}

// Respond presses the keys for option of prompt promptID, only if the pane
// has an adapter, is waiting, and shows that prompt both when the keys are
// chosen and just before the first key; keys after the first are not
// rechecked. A *Refusal means nothing was pressed. It returns the prompt and
// the option chosen.
func (r Responder) Respond(ctx context.Context, ref backend.PaneRef, promptID string, option int) (agent.Prompt, agent.Option, error) {
	var p agent.Prompt
	press := func() (err error) {
		p, err = r.press(ctx, ref, promptID, option)
		return err
	}
	if err := r.Dialogs.WithLock(ctx, ref, press); err != nil {
		return agent.Prompt{}, agent.Option{}, err
	}
	chosen := agent.Option{N: option}
	for _, o := range p.Options {
		if o.N == option {
			chosen.Label = o.Label
		}
	}
	return p, chosen, nil
}

func (r Responder) press(ctx context.Context, ref backend.PaneRef, promptID string, option int) (agent.Prompt, error) {
	ps, err := r.Reader.Inspect(ctx, ref)
	if err != nil {
		return agent.Prompt{}, err
	}
	if !ps.Adapted {
		return agent.Prompt{}, &Refusal{Kind: NoAdapter}
	}
	if !waiting(r.Rules, ps) {
		return agent.Prompt{}, &Refusal{Kind: NotWaiting, State: ps.State}
	}
	p, ok := ps.Adapter.Prompt(ps.Rec, ps.Screen)
	if !ok {
		return agent.Prompt{}, &Refusal{Kind: NoPrompt}
	}
	if p.ID != promptID {
		return agent.Prompt{}, &Refusal{Kind: OtherPrompt, Want: promptID, Shown: p.ID}
	}
	keys, err := ps.Adapter.AnswerKeys(p, option)
	if err != nil {
		return agent.Prompt{}, &Refusal{Kind: NoOption, Err: err}
	}
	rec, screen, err := r.Reader.Reread(ctx, ref)
	if err != nil {
		return agent.Prompt{}, err
	}
	if again, ok := ps.Adapter.Prompt(rec, screen); !ok || again.ID != promptID {
		return agent.Prompt{}, &Refusal{Kind: PromptChanged}
	}
	for _, k := range keys {
		if err := r.Backend.SendKey(ctx, ref, k); err != nil {
			return agent.Prompt{}, err
		}
	}
	return p, nil
}

// ClosePane closes a pane, then drops what is kept for it. Nothing is dropped
// if the close fails.
func ClosePane(ctx context.Context, be backend.Backend, ref backend.PaneRef, onClosed func(context.Context, backend.PaneRef) error) error {
	if err := be.ClosePane(ctx, ref); err != nil {
		return err
	}
	return onClosed(ctx, ref)
}
