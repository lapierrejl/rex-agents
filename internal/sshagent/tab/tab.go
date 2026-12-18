// Package tab keeps a forward in a tab of the caller's Rex session that runs
// forward-ssh-agent: closing the tab stops it.
package tab

import (
	"context"
	"errors"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent"
)

// ErrNoSession is a caller outside a Rex pane, with no session to open a tab in.
var ErrNoSession = errors.New("not in a Rex session")

// Tab is a Keeper. Program runs rex-agents; Env is the tab's REX_AGENTS_*
// variables, so it reads the caller's config.
type Tab struct {
	Backend backend.Backend
	Agent   remote.SSHAgent
	Program string
	Env     map[string]string
}

var _ sshagent.Keeper = Tab{}

func (t Tab) Up(ctx context.Context, to remote.Dest, session string) (bool, error) {
	return t.Agent.Forwarded(ctx, to, session)
}

func (t Tab) Start(ctx context.Context, to remote.Dest, pane string) (string, error) {
	self, in, err := t.Backend.Self(ctx)
	switch {
	case err != nil:
		return "", err
	case !in:
		return "", ErrNoSession
	}
	label := "ssh-agent@" + to.Name
	spec := backend.PaneSpec{Session: self.Session, TabLabel: label, Label: label, Argv: sshagent.Command(t.Program, to, pane), Env: t.Env}
	if _, err := t.Backend.CreatePane(ctx, spec); err != nil {
		return "", fmt.Errorf("cannot open tab %s: %w", label, err)
	}
	return label, nil
}
