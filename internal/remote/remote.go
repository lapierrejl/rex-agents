// Package remote is the only way a command leaves the machine: a Peer runs a
// rex-agents command line on another machine and returns its reply.
package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
)

// Origin is who a forwarded command runs for. Host is the sending machine's
// name and ID its host id, "" when it gave none. Pane and Label are empty for
// a caller outside a pane. MessageID names a send-agent-message so a repeat is
// stored once; it is empty for every other command.
type Origin struct{ Host, ID, Pane, Label, MessageID string }

// Reply is what the command printed on the other machine and its exit status.
type Reply struct {
	Exit           int
	Stdout, Stderr string
	Truncated      bool
}

// Peer runs argv, a whole rex-agents command line, on another machine. An
// error means no reply line came back; a reply with a non-zero Exit is not an
// error.
type Peer interface {
	Call(ctx context.Context, to Dest, from Origin, argv []string) (Reply, error)
}

// SSHAgent lends this machine's SSH agent to a session on another machine.
type SSHAgent interface {
	// Session is the session on to that pane is in, or the session
	// rex-agents uses there when pane is "". With to.ID set it fails with
	// ErrOtherMachine when the server is another machine.
	Session(ctx context.Context, to Dest, pane string) (string, error)
	// Forwarded reports whether an SSH agent forward is active for session.
	Forwarded(ctx context.Context, to Dest, session string) (bool, error)
	// Forward runs until stopped and returns its exit status.
	Forward(to Dest, session, agent string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
}

var (
	// ErrNoProgram is the other machine's program not being found there.
	ErrNoProgram = errors.New("rex-agents not found")
	// ErrUnknownOutcome is a call whose reply was lost after it may have run.
	ErrUnknownOutcome = errors.New("no reply; the command may have run")
	// ErrUnreachable is a call that never asked the other machine to run
	// anything: finding or making the session failed, or rex could not be
	// started. Nothing ran there. Mail to that machine is held and tried again.
	ErrUnreachable = errors.New("the other machine was not reached")
)

// NoReplyError is a call that failed with no reply line, so the command did
// not run: Status and Stderr are rex's.
type NoReplyError struct {
	Host   string
	Status int
	Stderr string
}

func (e *NoReplyError) Error() string {
	// A negative Status is a rex that gave no exit status; Stderr says why.
	if e.Status < 0 && e.Stderr != "" {
		return fmt.Sprintf("no reply from %s: %s", e.Host, e.Stderr)
	}
	return fmt.Sprintf("no reply from %s: rex exited %d: %s", e.Host, e.Status, e.Stderr)
}

var (
	// ErrReservedHost is a host name that means this machine.
	ErrReservedHost = errors.New("the host name is reserved for this machine")
	// ErrUnknownHost is a host in neither [hosts] nor rex's host list.
	ErrUnknownHost = errors.New("unknown host")
	// ErrOwnHost is a sender claiming this machine's own host.name.
	ErrOwnHost = errors.New("the sender is this machine")
	// ErrThisMachine is this machine where another one is needed.
	ErrThisMachine = errors.New("the host is this machine")
	// ErrNoRoute is a machine with no route to reach it by.
	ErrNoRoute = errors.New("the machine has no route")
)

// ErrOtherMachine is a route answering with another host id than the one the
// call wanted: nothing ran there.
var ErrOtherMachine = errors.New("the route now answers as another machine")

// UnreachableError is a server that could not be read, so nothing ran there.
type UnreachableError struct{ Err error }

func (e *UnreachableError) Error() string   { return e.Err.Error() }
func (e *UnreachableError) Unwrap() []error { return []error{ErrUnreachable, e.Err} }

// SharedIDError is a host id that two machines answer with, which names none.
type SharedIDError struct{ ID string }

func (e *SharedIDError) Error() string { return "two machines share the id " + e.ID }

// ChangedError is a machine that no longer answers as the id it was known by,
// after its routes were read again.
type ChangedError struct{ Name string }

func (e *ChangedError) Error() string { return e.Name + " is now a different machine" }
