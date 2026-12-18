package rex

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// receiveLabel labels every throwaway block a Peer runs on another machine.
const receiveLabel = "rex-agents-receive"

// streamEndGrace is how long a killed `rex run` gets to hand over what it
// already wrote before its stream is closed.
const streamEndGrace = time.Second

// programNotFoundExit is the shell's status for a command it cannot find.
const programNotFoundExit = 127

// Peer runs a command on another machine through `rex -S`: it runs that
// machine's `rex-agents receive` in a throwaway block of the session labelled
// Session, reads the reply line from the block and closes the block.
type Peer struct {
	Run Runner
	// Session labels the session on the other machine that holds the blocks.
	Session string
}

var (
	_ remote.Peer  = Peer{}
	_ remote.Hosts = Peer{}
)

//go:embed session.lua
var sessionScript string

// Call's `run --wait` is bounded only by ctx: the forwarded command may run
// longer than rex.call_timeout, which still bounds the short calls around it.
func (p Peer) Call(ctx context.Context, to remote.Dest, from remote.Origin, argv []string) (remote.Reply, error) {
	if len(to.Program) == 0 || to.Program[0] == "" {
		return remote.Reply{}, fmt.Errorf("hosts.%s.program is empty", to.Name)
	}
	session, err := p.session(ctx, to)
	if errors.Is(err, remote.ErrOtherMachine) {
		return remote.Reply{}, err
	}
	if err != nil {
		return remote.Reply{}, &remote.UnreachableError{Err: noReply(to.Name, err)}
	}
	st, err := p.startRun(ctx, to, session, from, argv)
	if err != nil {
		// rex itself did not start, so no request left this machine.
		return remote.Reply{}, &remote.UnreachableError{Err: noReply(to.Name, err)}
	}
	run := readRun(ctx, st)
	if run.block != "" {
		// The caller's context may be done already; the block must still go.
		defer p.closeBlock(context.WithoutCancel(ctx), to.Server, session, run.block)
	}
	return p.outcome(ctx, to, session, run)
}

// startRun starts the other machine's receive in a throwaway block.
func (p Peer) startRun(ctx context.Context, to remote.Dest, session string, from remote.Origin, argv []string) (Stream, error) {
	args := []string{"-S", to.Server, "run", "-s", session, "--focus=false", "--keep-open",
		"--label", receiveLabel, "--json", "--wait", "--"}
	args = append(args, receiveArgv(to.Program, from, argv)...)
	return p.Run.Stream(ctx, args...)
}

// runResult is what a started run gave: the block it made, "" when none was
// read, and the channel that carries rex's own exit once the stream ends.
type runResult struct {
	block string
	done  <-chan error
	st    Stream
}

// readRun reads the block id from the run's stream, which stays open until
// the command ends.
func readRun(ctx context.Context, st Stream) runResult {
	blockc := make(chan string, 1)
	donec := make(chan error, 1)
	go func() {
		var made struct {
			Blocks []string `json:"block_ids"`
		}
		dec := json.NewDecoder(st)
		if dec.Decode(&made) == nil && len(made.Blocks) > 0 {
			blockc <- made.Blocks[0]
		} else {
			blockc <- ""
		}
		_, _ = io.Copy(io.Discard, dec.Buffered())
		_, _ = io.Copy(io.Discard, st)
		donec <- st.Err()
	}()

	var block string
	select {
	case block = <-blockc:
	case <-ctx.Done():
		// The ended context kills rex, but a creation result it already wrote
		// is still in the stream, and that block must be closed. Close the
		// stream only if it does not end by itself.
		select {
		case block = <-blockc:
		case <-time.After(streamEndGrace):
			_ = st.Close()
			block = <-blockc
		}
	}
	return runResult{block: block, done: donec, st: st}
}

// outcome waits for the run to end and reads its reply from the block.
func (p Peer) outcome(ctx context.Context, to remote.Dest, session string, run runResult) (remote.Reply, error) {
	var runErr error
	select {
	case runErr = <-run.done:
	case <-ctx.Done():
		_ = run.st.Close()
		return remote.Reply{}, remote.ErrUnknownOutcome
	}
	if ctx.Err() != nil {
		return remote.Reply{}, remote.ErrUnknownOutcome
	}

	if run.block == "" {
		// rex starts the command just before it writes block_ids, so a run
		// that ended with none read may have started it.
		return remote.Reply{}, remote.ErrUnknownOutcome
	}
	out, err := p.Run.Run(ctx, "", "-S", to.Server, "capture", "-s", session, "-b", run.block, "--trim", "--unwrap")
	if err != nil || ctx.Err() != nil {
		return remote.Reply{}, remote.ErrUnknownOutcome
	}
	if r, ok := remote.DecodeReply(string(out)); ok {
		return r, nil
	}
	return remote.Reply{}, noRunReply(to.Name, runErr)
}

// noRunReply is the error for a run that ended with no reply line.
func noRunReply(host string, runErr error) error {
	var x *ExitError
	switch {
	case runErr == nil:
		return remote.ErrUnknownOutcome
	case errors.As(runErr, &x) && x.Code == programNotFoundExit:
		return remote.ErrNoProgram
	}
	return noReply(host, runErr)
}

// receiveArgv is the command line run on the other machine. Each argument
// stays a separate word; nothing is joined into a shell string.
func receiveArgv(program []string, from remote.Origin, argv []string) []string {
	out := append(append([]string(nil), program...), "receive")
	if from.Host != "" {
		out = append(out, "--from-host", from.Host)
	}
	if from.ID != "" {
		out = append(out, "--from-id", from.ID)
	}
	if from.Pane != "" {
		out = append(out, "--from-pane", from.Pane)
	}
	if from.Label != "" {
		out = append(out, "--from-label", from.Label)
	}
	if from.MessageID != "" {
		out = append(out, "--message-id", from.MessageID)
	}
	out = append(out, "--")
	return append(out, argv...)
}

// Listed is rex's host list. rex itself would take an unknown label as a DNS
// name, so the caller checks first.
func (p Peer) Listed(ctx context.Context) ([]remote.ListedHost, error) {
	hosts, err := p.hosts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remote.ListedHost, 0, len(hosts))
	for _, h := range hosts {
		if h.Host.Label != "" {
			out = append(out, remote.ListedHost{Label: h.Host.Label, Endpoints: h.Host.Endpoints})
		}
	}
	return out, nil
}

// Identify is the ids of the server reached as server, this machine's own when
// server is empty.
func (p Peer) Identify(ctx context.Context, server string) (backend.ServerID, error) {
	args := []string{"server", "status", "--json"}
	if server != "" {
		args = append([]string{"-S", server}, args...)
	}
	out, err := p.Run.Run(ctx, "", args...)
	if err != nil {
		return backend.ServerID{}, err
	}
	return parseServerID(out)
}

func parseServerID(out []byte) (backend.ServerID, error) {
	var st struct {
		Host     string `json:"host_id"`
		Instance string `json:"instance_id"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return backend.ServerID{}, fmt.Errorf("rex server status: unreadable output: %w", err)
	}
	return backend.ServerID{Host: st.Host, Instance: st.Instance}, nil
}

type listedHost struct {
	Host struct {
		Label     string   `json:"label"`
		Endpoints []string `json:"endpoints"`
	} `json:"host"`
}

func (p Peer) hosts(ctx context.Context) ([]listedHost, error) {
	out, err := p.Run.Run(ctx, "", "hosts", "list", "--json")
	if err != nil {
		return nil, err
	}
	var list struct {
		Hosts []listedHost `json:"hosts"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("rex hosts list: unreadable output: %w", err)
	}
	return list.Hosts, nil
}

// session is the id of the session labelled p.Session on to.Server. With
// to.Check CheckID, one script checks the server's host id and finds or makes the
// session, so the machine cannot change in between; remote.ErrOtherMachine is
// another host id, and a server whose ids could not be read is an error.
func (p Peer) session(ctx context.Context, to remote.Dest) (string, error) {
	if err := checkLabel("remote.session", p.Session); err != nil {
		return "", err
	}
	if to.Check == remote.CheckID {
		return p.checkedSession(ctx, to)
	}
	return p.openSession(ctx, to.Server)
}

func (p Peer) checkedSession(ctx context.Context, to remote.Dest) (string, error) {
	enc, err := json.Marshal(map[string]string{"want": to.ID, "label": p.Session})
	if err != nil {
		return "", err
	}
	out, err := p.Run.Run(ctx, sessionScript, "-S", to.Server, "do", "-", "--json", "--args", string(enc))
	if err != nil {
		return "", err
	}
	var res struct {
		Session     string `json:"session"`
		Other       bool   `json:"other"`
		StatusError string `json:"status_error"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return "", fmt.Errorf("rex -S %s do: unreadable output: %w", to.Server, err)
	}
	switch {
	case res.StatusError != "":
		return "", fmt.Errorf("rex -S %s do: server.status: %s", to.Server, res.StatusError)
	case res.Other:
		return "", remote.ErrOtherMachine
	case res.Session == "":
		return "", fmt.Errorf("rex -S %s do: no session in %q", to.Server, out)
	}
	return res.Session, nil
}

// check is remote.ErrOtherMachine when to's server is not the machine to.ID
// names; CheckNone is no check.
func (p Peer) check(ctx context.Context, to remote.Dest) error {
	if to.Check == remote.CheckNone {
		return nil
	}
	id, err := p.Identify(ctx, to.Server)
	switch {
	case err != nil:
		return err
	case !remote.AnswersAs(to, id):
		return remote.ErrOtherMachine
	}
	return nil
}

// openSession is the lowest session labelled p.Session, made when none is.
// Rex refuses a label that two sessions share, so later calls name it by id.
func (p Peer) openSession(ctx context.Context, server string) (string, error) {
	out, err := p.Run.Run(ctx, "", "-S", server, "ls", "--json")
	if err != nil {
		return "", err
	}
	var ls struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(out, &ls); err != nil {
		return "", fmt.Errorf("rex -S %s ls: unreadable output: %w", server, err)
	}
	var id string
	for _, s := range ls.Sessions {
		if s.Label == p.Session && (id == "" || s.ID < id) {
			id = s.ID
		}
	}
	if id != "" {
		return id, nil
	}
	out, err = p.Run.Run(ctx, "", "-S", server, "new", p.Session, "--json")
	if err != nil {
		return "", err
	}
	var made struct {
		ID string `json:"session_id"`
	}
	if err := json.Unmarshal(out, &made); err != nil || made.ID == "" {
		return "", fmt.Errorf("rex -S %s new: unreadable output: %q", server, out)
	}
	return made.ID, nil
}

// closeBlock closes only this caller's block. A block already gone is not an
// error worth reporting: the reply, or its absence, is already decided.
func (p Peer) closeBlock(ctx context.Context, server, session, block string) {
	_, _ = p.Run.Run(ctx, "", "-S", server, "block", "close", "-s", session, block)
}

func noReply(host string, err error) *remote.NoReplyError {
	var x *ExitError
	if errors.As(err, &x) {
		return &remote.NoReplyError{Host: host, Status: x.Code, Stderr: strings.TrimSpace(x.Stderr)}
	}
	return &remote.NoReplyError{Host: host, Status: -1, Stderr: err.Error()}
}
