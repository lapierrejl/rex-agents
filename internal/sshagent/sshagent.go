// Package sshagent holds the seams to the SSH agent. Keeper keeps this
// machine's agent forwarded to a session on another machine, and tab keeps one
// in a tab of the caller's Rex session. Answerer asks whether an agent answers
// on a socket, and socket asks it over the agent protocol. fake is for tests.
package sshagent

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

// Keeper keeps a forward of this machine's SSH agent running.
type Keeper interface {
	// Up reports whether a forward is active for session on to's server.
	Up(ctx context.Context, to remote.Dest, session string) (bool, error)
	// Start starts one for the session that pane is in on to, and returns
	// where it runs, named as the person sees it.
	Start(ctx context.Context, to remote.Dest, pane string) (where string, err error)
}

// Answerer asks whether an SSH agent answers on a socket.
type Answerer interface {
	// Answer returns nil when an agent replied on socket, and otherwise an
	// error saying why not.
	Answer(ctx context.Context, socket string) error
}

// Command is the command line, run with program, that forwards the agent to
// the session pane is in on to until it is stopped. It names the machine by
// its id when it has one, so a label that moves cannot change which machine
// the command reaches.
func Command(program string, to remote.Dest, pane string) []string {
	host := to.Name
	if to.Check == remote.CheckID {
		host = to.ID
	}
	return []string{program, "forward-ssh-agent", "--host", host, "-w", pane}
}
