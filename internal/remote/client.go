package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/clock"
)

// Exit statuses a reply carries, which the client reads: they are part of the
// wire contract between machines on different versions.
const (
	// ExitFailed is a command that refused or failed.
	ExitFailed = 1
	// ExitTimeout is a wait that timed out.
	ExitTimeout = 2
	// ExitUnknown is a command whose reply was lost: it may have run.
	ExitUnknown = 4
)

// maxWaitMS is the longest wait in milliseconds a time.Duration holds.
const maxWaitMS = math.MaxInt64 / int64(time.Millisecond)

// Client runs commands on another machine through Peer. Each call is bounded
// by Timeout; a wait is sent in calls of at most WaitSlice.
type Client struct {
	Peer               Peer
	Clock              clock.Clock
	Timeout, WaitSlice time.Duration
}

// CallKind is why a call returned no reply.
type CallKind int

const (
	// Unknown: the reply was lost, or the call ran out of time; the command
	// may have run.
	Unknown CallKind = iota
	// NoProgram: rex-agents was not found on the other machine.
	NoProgram
	// NoReply: rex failed with no reply line, so the command did not run.
	NoReply
	// Other: any other failure to call.
	Other
)

// CallError is a call that got no reply from Host. Waiting is set when the
// call was a slice of a wait.
type CallError struct {
	Kind    CallKind
	Host    string
	Waiting bool
	Err     error
}

func (e *CallError) Error() string { return fmt.Sprintf("no reply from %s: %v", e.Host, e.Err) }
func (e *CallError) Unwrap() error { return e.Err }

// ErrTooOld is Host's rex-agents refusing What, a command or flag it predates.
type ErrTooOld struct{ Host, What string }

func (e ErrTooOld) Error() string {
	return fmt.Sprintf("%s's rex-agents is too old for %s", e.Host, e.What)
}

// BadReplyError is Host answering What with output that is not its result.
type BadReplyError struct{ Host, What, Stdout string }

func (e *BadReplyError) Error() string {
	return fmt.Sprintf("%s answered %s with %q", e.Host, e.What, e.Stdout)
}

// Queued is an entry queued on another machine.
type Queued struct{ ID, Pane string }

// Call runs argv on to, bounded by Timeout plus extra.
func (c Client) Call(ctx context.Context, to Dest, from Origin, argv []string, extra time.Duration) (Reply, error) {
	call, cancel := context.WithTimeout(ctx, c.Timeout+extra)
	defer cancel()
	reply, err := c.Peer.Call(call, to, from, argv)
	if err != nil {
		return reply, Classify(ctx, call, to.Name, err)
	}
	return reply, nil
}

// Wait sends a wait to another machine in calls of at most WaitSlice, each
// bounded by Timeout on top of its slice, so a machine that stops answering
// ends the wait. argv gives the command line for a slice of ms milliseconds.
// A slice that times out there while time is left is sent again, and its
// reply is dropped; the last reply is returned. A timeoutMS out of range is
// passed on as it is, in one call, for the other machine to refuse.
func (c Client) Wait(ctx context.Context, to Dest, from Origin, timeoutMS int64, argv func(ms int64) []string) (Reply, error) {
	if timeoutMS < 0 || timeoutMS > maxWaitMS {
		return c.Call(ctx, to, from, argv(timeoutMS), 0)
	}
	slice := c.WaitSlice.Milliseconds()
	left := timeoutMS
	for {
		ms := slice
		if timeoutMS > 0 {
			ms = min(slice, left)
		}
		reply, err := c.waitCall(ctx, to, from, argv(ms), time.Duration(ms)*time.Millisecond)
		if err != nil {
			return reply, err
		}
		left -= ms
		if reply.Exit != ExitTimeout || timeoutMS > 0 && left <= 0 {
			return reply, nil
		}
	}
}

// waitCall is one slice of a wait. Its bound runs on Clock, as the slice's
// --timeout does on the other machine.
func (c Client) waitCall(parent context.Context, to Dest, from Origin, argv []string, slice time.Duration) (Reply, error) {
	ctx, cancel := context.WithCancelCause(parent)
	t := c.Clock.AfterFunc(c.Timeout+slice, func() { cancel(context.DeadlineExceeded) })
	defer func() { t.Stop(); cancel(nil) }()
	reply, err := c.Peer.Call(ctx, to, from, argv)
	switch {
	case err == nil:
		return reply, nil
	case parent.Err() == nil && (errors.Is(err, ErrUnknownOutcome) || errors.Is(context.Cause(ctx), context.DeadlineExceeded)):
		return reply, &CallError{Kind: Unknown, Host: to.Name, Waiting: true, Err: err}
	}
	return reply, Classify(parent, ctx, to.Name, err)
}

// QueueAndWait queues text for pane on to with queue --json, tells queued,
// then waits there for the entry with waitArgv, as Wait does. A refused
// queue is returned as its reply, with no wait.
func (c Client) QueueAndWait(ctx context.Context, to Dest, from Origin, pane, text string, timeoutMS int64, waitArgv func(ms int64, id string) []string, queued func(Queued)) (Queued, Reply, error) {
	reply, err := c.Call(ctx, to, from, []string{"queue", "--json=true", "--window=" + pane, "--", text}, 0)
	if err != nil {
		return Queued{}, reply, err
	}
	if reply.Exit != 0 {
		if strings.Contains(reply.Stderr, "unknown flag: --json") {
			return Queued{}, reply, ErrTooOld{to.Name, "queue --wait"}
		}
		return Queued{}, reply, nil
	}
	var q Queued
	if err := json.Unmarshal([]byte(reply.Stdout), &q); err != nil || q.ID == "" {
		return Queued{}, reply, &BadReplyError{to.Name, "queue --json", reply.Stdout}
	}
	queued(q)
	reply, err = c.Wait(ctx, to, from, timeoutMS, func(ms int64) []string { return waitArgv(ms, q.ID) })
	if err != nil {
		return q, reply, err
	}
	if EntryRefused(reply) {
		return q, reply, ErrTooOld{to.Name, "wait-for entry"}
	}
	return q, reply, nil
}

// EntryRefused reports whether reply is an older rex-agents refusing a
// forwarded wait-for entry: it has no entry command, so it reads the
// --timeout every slice carries as a flag of wait-for, which has none.
func EntryRefused(reply Reply) bool {
	return reply.Exit == ExitFailed && strings.Contains(reply.Stderr, "unknown flag: --timeout")
}

// SenderRefused reports whether reply is the other machine's receive refusing
// this machine as a sender it does not know.
func SenderRefused(reply Reply) bool {
	return reply.Exit != 0 && strings.Contains(reply.Stderr, "so a reply could not reach it")
}

// Classify is err, from a call to host bounded by ctx within parent, as the
// outcome table of DESIGN-remote.md section 4 gives it: parent's own error
// when parent ended, else a *CallError. The deadline is read from ctx, never
// from rex.
func Classify(parent, ctx context.Context, host string, err error) error {
	var noReply *NoReplyError
	var changed *ChangedError
	switch {
	case parent.Err() != nil:
		return parent.Err()
	case errors.As(err, &changed):
		return err
	case errors.Is(err, ErrUnknownOutcome), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &CallError{Kind: Unknown, Host: host, Err: err}
	case errors.Is(err, ErrNoProgram):
		return &CallError{Kind: NoProgram, Host: host, Err: err}
	case errors.As(err, &noReply):
		return &CallError{Kind: NoReply, Host: host, Err: err}
	}
	return &CallError{Kind: Other, Host: host, Err: err}
}
