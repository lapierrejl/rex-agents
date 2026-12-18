// Package app is the workflows behind the commands, each in a file named for
// it. It prints nothing; the CLI owns all text.
package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// Outcomes of a start.
const (
	OutcomeReady       = "ready"
	OutcomeNotLoggedIn = "not_logged_in"
	OutcomeTrustPrompt = "trust_prompt"
	OutcomeTimeout     = "timeout"
	OutcomeExited      = "exited"
)

type StartResult struct {
	Outcome string   `json:"outcome"`
	Pane    string   `json:"pane,omitempty"`
	Session string   `json:"session,omitempty"`
	Name    string   `json:"name"`
	Harness string   `json:"harness"`
	Tab     string   `json:"tab"`
	Argv    []string `json:"argv"`
}

// Ready is whether the agent ended ready; any other outcome is a start that
// failed, and start-agent exits 1 for it.
func (r StartResult) Ready() bool { return r.Outcome == OutcomeReady }

// ErrNotInPane: the caller is not in a Rex pane, and named no session or
// mailbox in place of its own.
var ErrNotInPane = errors.New("not in a Rex pane")

// UnknownHarnessError names a harness no adapter is configured for.
type UnknownHarnessError struct {
	Name  string
	Known []string
}

func (e *UnknownHarnessError) Error() string {
	return fmt.Sprintf("unknown harness %q (configured: %s)", e.Name, strings.Join(e.Known, ", "))
}

type StartRequest struct {
	Harness, Name, Cwd string
	// Session to start in; empty means the caller's.
	Session string
	Flags   AgentFlags
}

// Starter starts an agent in a pane of the agents tab and waits until it is
// ready.
type Starter struct {
	Backend  backend.Backend
	Adapters *agent.Registry
	Clock    clock.Clock
	// Dialogs answers the trust dialog when the config accepts it.
	Dialogs *Dialogs
	// Tab is layout.agents_tab; Timeout is timing.start_timeout; Poll is
	// timing.poll.
	Tab           string
	Timeout, Poll time.Duration
	// Environ is the caller's environment; its REX_AGENTS_* variables go to
	// the pane, so an agent talks to the same config and state as whoever
	// started it.
	Environ func() []string
}

// Start creates the pane and waits for its readiness. A result with a pane
// is returned alongside an error that came after the pane was created.
func (s Starter) Start(ctx context.Context, req StartRequest) (StartResult, error) {
	ad, ok := s.Adapters.ByName(req.Harness)
	if !ok {
		return StartResult{}, &UnknownHarnessError{Name: req.Harness, Known: s.Adapters.Names()}
	}
	session := req.Session
	if session == "" {
		self, ok, err := s.Backend.Self(ctx)
		if err != nil {
			return StartResult{}, fmt.Errorf("cannot tell which pane this is: %w", err)
		}
		if !ok {
			return StartResult{}, ErrNotInPane
		}
		session = self.Session
	}
	res := StartResult{Name: req.Name, Harness: req.Harness, Tab: s.Tab, Session: session, Argv: req.Flags.argv(ad)}
	ref, err := s.Backend.CreatePane(ctx, backend.PaneSpec{
		Session: session, TabLabel: res.Tab, Label: req.Name, Cwd: req.Cwd, Argv: res.Argv, Env: s.paneEnv(),
	})
	if err != nil {
		return res, err
	}
	res.Pane = ref.Pane
	if err := s.Dialogs.Register(ctx, ref); err != nil {
		return res, fmt.Errorf("registering the pane: %w", err)
	}
	res.Outcome, err = s.awaitReady(ctx, ad, ref)
	return res, err
}

// awaitReady polls until the adapter reads the pane as ready, a trust or login
// screen, an exit, or the timeout.
func (s Starter) awaitReady(ctx context.Context, ad *agent.Adapter, ref backend.PaneRef) (string, error) {
	deadline := s.Clock.Now().Add(s.Timeout)
	read := func() (agent.Readiness, error) {
		rec, screen, err := readPane(ctx, s.Backend, ref)
		if err != nil {
			return 0, err
		}
		return ad.Readiness(rec, screen), nil
	}
	declined := false
	for {
		rd, err := read()
		if errors.Is(err, backend.ErrNoPane) {
			return OutcomeExited, nil
		}
		if err != nil {
			return "", err
		}
		if rd == agent.TrustPrompt && !declined {
			accepted, err := s.Dialogs.AcceptTrust(ctx, ad, ref)
			if errors.Is(err, backend.ErrNoPane) {
				return OutcomeExited, nil
			}
			if err != nil {
				return "", err
			}
			// Nothing sent means the config does not accept it, or the
			// watcher just did: read the screen once more before deciding.
			declined = !accepted
			continue
		}
		switch rd {
		case agent.Ready:
			return OutcomeReady, nil
		case agent.NotLoggedIn:
			return OutcomeNotLoggedIn, nil
		case agent.TrustPrompt:
			return OutcomeTrustPrompt, nil
		}
		if !s.Clock.Now().Before(deadline) {
			return OutcomeTimeout, nil
		}
		if err := clock.Sleep(ctx, s.Clock, s.Poll); err != nil {
			return "", err
		}
	}
}

// paneEnv is the caller's REX_AGENTS_* variables. A pane's environment comes
// from the Rex server, not from the process that asked for it.
func (s Starter) paneEnv() map[string]string {
	return config.PrefixedEnv(s.Environ())
}
