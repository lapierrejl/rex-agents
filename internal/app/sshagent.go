package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent"
)

// LendFlag is start-agent's --forward-ssh-agent.
type LendFlag int

const (
	// LendUnset: the flag was not given.
	LendUnset LendFlag = iota
	// LendOn: the flag was given true.
	LendOn
	// LendOff: the flag was given false.
	LendOff
)

// LendsSSHAgent is whether start-agent on a machine lends it this machine's
// SSH agent: the flag when given, else whether listed says the machine is in
// ssh_agent.hosts, which is asked only then.
func LendsSSHAgent(listed func() bool, flag LendFlag) bool {
	switch flag {
	case LendOn:
		return true
	case LendOff:
		return false
	}
	return listed()
}

type LendOutcome int

const (
	// Lending: a forward was started, at Where.
	Lending LendOutcome = iota
	// AlreadyLent: one was already up for the session.
	AlreadyLent
	// NotLent: none was started, for Err.
	NotLent
)

// Lent is what Lend did. Command forwards the agent by hand.
type Lent struct {
	Outcome LendOutcome
	Where   string
	Err     error
	Command []string
}

// Lender lends this machine's SSH agent to the session of a pane on another
// machine. Program runs rex-agents.
type Lender struct {
	Keeper  sshagent.Keeper
	Program string
}

func (l Lender) Lend(ctx context.Context, to remote.Dest, session, pane string) Lent {
	out := Lent{Command: sshagent.Command(l.Program, to, pane)}
	up, err := l.Keeper.Up(ctx, to, session)
	switch {
	case err != nil:
		out.Outcome, out.Err = NotLent, err
	case up:
		out.Outcome = AlreadyLent
	default:
		out.Where, out.Err = l.Keeper.Start(ctx, to, pane)
		if out.Err != nil {
			out.Outcome = NotLent
		}
	}
	return out
}

// LendingStart is start-agent on another machine that lends it the SSH agent.
type LendingStart struct {
	Peer   remote.Peer
	Lender Lender
}

// LendingStartResult is the other machine's reply. Start is nil when the
// reply is not a start result, which is shown as it came; Lent is nil unless
// the start succeeded.
type LendingStartResult struct {
	Reply remote.Reply
	Start *StartResult
	Lent  *Lent
}

// Start runs start-agent on to with --json, to learn the pane: argv is the
// caller's command line with the flags in set given those values. An error is
// the call's: no reply came.
func (s LendingStart) Start(ctx context.Context, to remote.Dest, from remote.Origin, argv func(set map[string]string) []string) (LendingStartResult, error) {
	reply, err := s.Peer.Call(ctx, to, from, argv(map[string]string{"json": "true"}))
	if err != nil {
		return LendingStartResult{}, err
	}
	out := LendingStartResult{Reply: reply}
	var res StartResult
	if json.Unmarshal([]byte(reply.Stdout), &res) != nil || res.Outcome == "" {
		return out, nil
	}
	out.Start = &res
	if reply.Exit == 0 {
		lent := s.Lender.Lend(ctx, to, res.Session, res.Pane)
		out.Lent = &lent
	}
	return out, nil
}

// SessionError is a session on Host that could not be found or reached.
type SessionError struct {
	Host string
	Err  error
}

func (e *SessionError) Error() string { return fmt.Sprintf("%s: %v", e.Host, e.Err) }
func (e *SessionError) Unwrap() error { return e.Err }

// SSHAgentForward is forward-ssh-agent: it lends this machine's SSH agent to
// a session on another machine until stopped.
type SSHAgentForward struct {
	Directory remote.Directory
	Agent     remote.SSHAgent
}

type ForwardRequest struct {
	Host, Pane, Agent string
	Stdin             io.Reader
	Stdout, Stderr    io.Writer
}

// Run picks the session, the one req.Pane is in or rex-agents' own, tells
// onSession, and forwards until stopped, returning the forward's exit
// status. A req.Host that names no other machine fails with
// remote.ErrThisMachine, remote.ErrReservedHost, remote.ErrUnknownHost or the
// lookup's error.
func (f SSHAgentForward) Run(ctx context.Context, req ForwardRequest, onSession func(host, session string)) (int, error) {
	m, err := f.Directory.Host(ctx, req.Host)
	if err != nil {
		return 0, err
	}
	to, err := m.Dest()
	if err != nil {
		return 0, err
	}
	var session string
	err = remote.Reach{Directory: f.Directory}.Try(ctx, to, func(h remote.Dest) (err error) {
		session, err = f.Agent.Session(ctx, h, req.Pane)
		to = h
		return err
	})
	var changed *remote.ChangedError
	if errors.As(err, &changed) {
		return 0, err
	}
	if err != nil {
		return 0, &SessionError{to.Name, err}
	}
	onSession(to.Name, session)
	return f.Agent.Forward(to, session, req.Agent, req.Stdin, req.Stdout, req.Stderr)
}
