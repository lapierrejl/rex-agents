package rex

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

const (
	peerServer = "box.example.ts.net"
	runBlock   = "block:01a27aaa-ea21-7db3-8e2a-d02097c1ef90"   // testdata/remote_run.json
	lowSession = "session:01a27aaa-e9c9-7625-ac8b-fdcf85654496" // lowest "rex-agents" in remote_ls_two.json
)

var peerHost = remote.Dest{Name: "box", Server: peerServer, Program: []string{"/opt/bin/rex-agents", "--config", "/etc/ra.toml"}}

// peerRunner answers Run by rules and Stream (the `run --wait`) by stream.
type peerRunner struct {
	*scripted
	stream     func(ctx context.Context) Stream
	streamArgs []string
	// startErr is rex itself failing to start for the run.
	startErr error
}

func (r *peerRunner) Stream(ctx context.Context, args ...string) (Stream, error) {
	r.streamArgs = args
	if r.startErr != nil {
		return nil, r.startErr
	}
	return r.stream(ctx), nil
}

// closed reports whether this block, and only it, was closed.
func (r *peerRunner) closed(t *testing.T, session, block string) {
	t.Helper()
	var n int
	for _, c := range r.calls {
		if slices.Contains(c.args, "close") {
			n++
			want := []string{"-S", peerServer, "block", "close", "-s", session, block}
			if !slices.Equal(c.args, want) {
				t.Errorf("close call = %q, want %q", c.args, want)
			}
		}
	}
	if n != 1 {
		t.Errorf("block closed %d times, want once", n)
	}
}

// ran is a run --wait that printed out and exited with err.
func ran(out string, err error) func(context.Context) Stream {
	return func(context.Context) Stream { return fakeStream{strings.NewReader(out), err} }
}

// hangs prints the creation result, then runs until its context ends or it
// is closed, as a killed `rex run --wait` does.
func hangs(t *testing.T) func(context.Context) Stream {
	created := fixture(t, "remote_run.json")
	return func(ctx context.Context) Stream {
		pr, pw := io.Pipe()
		go func() {
			_, _ = pw.Write([]byte(created))
			<-ctx.Done()
			pw.CloseWithError(ctx.Err())
		}()
		return &pipeStream{pr}
	}
}

type pipeStream struct{ *io.PipeReader }

func (s *pipeStream) Err() error { return &ExitError{Code: -1} }

func newPeerRunner(t *testing.T, capture rule, stream func(context.Context) Stream) *peerRunner {
	return &peerRunner{
		scripted: &scripted{rules: []rule{
			{has: []string{"ls", "--json"}, out: fixture(t, "remote_ls_two.json")},
			{has: []string{"capture"}, out: capture.out, err: capture.err},
			{has: []string{"block", "close"}},
		}},
		stream: stream,
	}
}

func TestPeerOutcomes(t *testing.T) {
	reply := remote.EncodeReply(remote.Reply{Exit: 2, Stdout: "out\n", Stderr: "timed out\n"}, 1<<20)
	gone := &ExitError{Code: notFoundExit, Stderr: "Error: block target not found"}
	for name, tc := range map[string]struct {
		capture   rule
		runOut    string
		runErr    error
		want      remote.Reply
		wantErr   error
		wantNo    *remote.NoReplyError
		wantClose bool
	}{
		"a reply line": {
			capture: rule{out: "\n" + reply + "\n"},
			want:    remote.Reply{Exit: 2, Stdout: "out\n", Stderr: "timed out\n"}, wantClose: true,
		},
		"run exits 127 with no reply": {
			capture: rule{out: "zsh:1: command not found: rex-agents\n"},
			runErr:  &ExitError{Code: 127, Stderr: "Error: exit status 127"},
			wantErr: remote.ErrNoProgram, wantClose: true,
		},
		"run exits otherwise with no reply": {
			capture: rule{out: "Error: unknown command \"receive\"\n"},
			runErr:  &ExitError{Code: 1, Stderr: "Error: exit status 1\n"},
			wantNo:  &remote.NoReplyError{Host: "box", Status: 1, Stderr: "Error: exit status 1"}, wantClose: true,
		},
		"run fails before a block id is read": {
			runErr:  &ExitError{Code: 3, Stderr: "Error: session target not found"},
			wantErr: remote.ErrUnknownOutcome,
		},
		"run exits 0 and the block is gone": {
			capture: rule{err: gone}, wantErr: remote.ErrUnknownOutcome, wantClose: true,
		},
		"run exits non-zero and the block is gone": {
			capture: rule{err: gone}, runErr: &ExitError{Code: 1, Stderr: "Error: connection reset"},
			wantErr: remote.ErrUnknownOutcome, wantClose: true,
		},
		"run exits 0 and the reply line is gone": {
			capture: rule{out: "something else\n"}, wantErr: remote.ErrUnknownOutcome, wantClose: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := tc.runOut
			if tc.wantClose {
				out = fixture(t, "remote_run.json")
			}
			r := newPeerRunner(t, tc.capture, ran(out, tc.runErr))
			got, err := Peer{Run: r, Session: "rex-agents"}.Call(context.Background(), peerHost, remote.Origin{Host: "mac"}, []string{"list-agents"})
			if tc.wantNo != nil {
				var no *remote.NoReplyError
				if !errors.As(err, &no) || *no != *tc.wantNo {
					t.Fatalf("err = %v, want %+v", err, tc.wantNo)
				}
			}
			switch {
			case tc.wantErr != nil && !errors.Is(err, tc.wantErr):
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			case errors.Is(err, remote.ErrUnreachable):
				t.Fatalf("err = %v is unreachable, but run was called", err)
			case tc.wantErr == nil && tc.wantNo == nil && err != nil:
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			case got != tc.want:
				t.Fatalf("reply = %+v, want %+v", got, tc.want)
			}
			if tc.wantClose {
				r.closed(t, lowSession, runBlock)
			} else if slices.ContainsFunc(r.calls, func(c call) bool { return slices.Contains(c.args, "close") }) {
				t.Errorf("closed a block it never made: %v", r.calls)
			}
		})
	}
}

func TestPeerIsUnreachableWhenTheSessionCannotBeFoundOrMade(t *testing.T) {
	down := &ExitError{Code: 1, Stderr: "Error: connect: connection refused"}
	for name, rules := range map[string][]rule{
		"ls fails":  {{has: []string{"ls", "--json"}, err: down}},
		"new fails": {{has: []string{"ls", "--json"}, out: `{"sessions":[]}`}, {has: []string{"new"}, err: down}},
	} {
		t.Run(name, func(t *testing.T) {
			r := &peerRunner{scripted: &scripted{rules: rules}, stream: func(context.Context) Stream {
				t.Fatal("run was called")
				return nil
			}}
			_, err := Peer{Run: r, Session: "rex-agents"}.Call(context.Background(), peerHost, remote.Origin{Host: "mac"}, []string{"list-agents"})
			var no *remote.NoReplyError
			if !errors.Is(err, remote.ErrUnreachable) || !errors.As(err, &no) || no.Status != 1 {
				t.Fatalf("err = %v, want ErrUnreachable with rex's status", err)
			}
		})
	}
}

func TestPeerIsUnreachableWhenRexCannotStartTheRun(t *testing.T) {
	r := newPeerRunner(t, rule{}, nil)
	r.startErr = errors.New("exec: \"rex\": executable file not found in $PATH")
	_, err := Peer{Run: r, Session: "rex-agents"}.Call(context.Background(), peerHost, remote.Origin{Host: "mac"}, []string{"list-agents"})
	if !errors.Is(err, remote.ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}

func TestPeerUsesLowestSessionByID(t *testing.T) {
	r := newPeerRunner(t, rule{out: remote.EncodeReply(remote.Reply{}, 10)}, ran(fixture(t, "remote_run.json"), nil))
	if _, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), peerHost, remote.Origin{Host: "mac"}, []string{"list-agents"}); err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(r.streamArgs, "-s"); i < 0 || r.streamArgs[i+1] != lowSession {
		t.Errorf("run args = %q, want -s %s", r.streamArgs, lowSession)
	}
	r.closed(t, lowSession, runBlock)
}

func TestPeerMakesTheSessionWhenNoneHasTheLabel(t *testing.T) {
	made := "session:01a27aaa-e9c9-7625-ac8b-fdcf85654496" // testdata/remote_new.json
	r := &peerRunner{
		scripted: &scripted{rules: []rule{
			{has: []string{"ls", "--json"}, out: `{"sessions":[{"session_id":"session:0","label":"other"}]}`},
			{has: []string{"new", "rex-agents", "--json"}, out: fixture(t, "remote_new.json")},
			{has: []string{"capture"}, out: remote.EncodeReply(remote.Reply{}, 10)},
			{has: []string{"block", "close"}},
		}},
		stream: ran(fixture(t, "remote_run.json"), nil),
	}
	if _, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), peerHost, remote.Origin{Host: "mac"}, []string{"list-agents"}); err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(r.streamArgs, "-s"); i < 0 || r.streamArgs[i+1] != made {
		t.Errorf("run args = %q, want -s %s", r.streamArgs, made)
	}
	r.closed(t, made, runBlock)
}

func TestPeerClosesItsBlockWhenTheContextEnds(t *testing.T) {
	for name, ctxOf := range map[string]func() (context.Context, context.CancelFunc){
		"deadline": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Millisecond)
		},
		"cancelled": func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(20*time.Millisecond, cancel)
			return ctx, cancel
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := ctxOf()
			defer cancel()
			r := newPeerRunner(t, rule{}, hangs(t))
			_, err := Peer{Run: r, Session: "rex-agents"}.Call(ctx, peerHost, remote.Origin{Host: "mac"}, []string{"wait-for", "agent-state"})
			if !errors.Is(err, remote.ErrUnknownOutcome) {
				t.Fatalf("err = %v, want ErrUnknownOutcome", err)
			}
			r.closed(t, lowSession, runBlock)
		})
	}
}

// slowStream is a `run --wait` whose creation result, if any, is readable only
// once its context ends and the process has been killed: it was written but
// not yet read. Close discards anything unread, as closing a pipe does.
type slowStream struct {
	ctx     context.Context
	out     string // empty: the result is never written, and only Close ends a read
	closedc chan struct{}
	once    sync.Once
	rest    *strings.Reader
}

func (s *slowStream) Read(p []byte) (int, error) {
	if s.rest != nil {
		return s.rest.Read(p)
	}
	if s.out != "" {
		select {
		case <-s.ctx.Done():
			time.Sleep(10 * time.Millisecond) // the kill landing
		case <-s.closedc:
		}
	}
	select {
	case <-s.closedc:
		return 0, io.ErrClosedPipe
	default:
	}
	if s.out == "" {
		<-s.closedc
		return 0, io.ErrClosedPipe
	}
	s.rest = strings.NewReader(s.out)
	return s.rest.Read(p)
}

func (s *slowStream) Close() error { s.once.Do(func() { close(s.closedc) }); return nil }
func (s *slowStream) Err() error   { return &ExitError{Code: -1} }

func TestPeerWhenTheContextEndsBeforeTheCreationResultIsRead(t *testing.T) {
	for name, tc := range map[string]struct {
		out       string
		wantClose bool
	}{
		"never written":     {},
		"written, not read": {out: fixture(t, "remote_run.json"), wantClose: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			r := newPeerRunner(t, rule{}, func(ctx context.Context) Stream {
				return &slowStream{ctx: ctx, out: tc.out, closedc: make(chan struct{})}
			})
			errc := make(chan error, 1)
			go func() {
				_, err := Peer{Run: r, Session: "rex-agents"}.Call(ctx, peerHost, remote.Origin{Host: "mac"}, []string{"wait-for", "agent-state"})
				errc <- err
			}()
			select {
			case err := <-errc:
				if !errors.Is(err, remote.ErrUnknownOutcome) {
					t.Fatalf("err = %v, want ErrUnknownOutcome", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Call did not return after its context ended")
			}
			if tc.wantClose {
				r.closed(t, lowSession, runBlock)
			}
		})
	}
}

func TestPeerPassesArgumentsAsSeparateWords(t *testing.T) {
	text := "it's \"quoted\" $HOME `x`\nsecond line"
	r := newPeerRunner(t, rule{out: remote.EncodeReply(remote.Reply{}, 10)}, ran(fixture(t, "remote_run.json"), nil))
	from := remote.Origin{Host: "mac", ID: "h-mac", Pane: "block:1", Label: "orch $x"}
	if _, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), peerHost, from, []string{"queue", "-w", "worker", text}); err != nil {
		t.Fatal(err)
	}
	want := []string{"-S", peerServer, "run", "-s", lowSession, "--focus=false", "--keep-open", "--label", "rex-agents-receive", "--json", "--wait", "--",
		"/opt/bin/rex-agents", "--config", "/etc/ra.toml", "receive", "--from-host", "mac", "--from-id", "h-mac", "--from-pane", "block:1", "--from-label", "orch $x",
		"--", "queue", "-w", "worker", text}
	if !slices.Equal(r.streamArgs, want) {
		t.Errorf("run args =\n%q\nwant\n%q", r.streamArgs, want)
	}
}

func TestPeerPassesTheSendersNameOnlyWhenItHasOne(t *testing.T) {
	r := newPeerRunner(t, rule{out: remote.EncodeReply(remote.Reply{}, 10)}, ran(fixture(t, "remote_run.json"), nil))
	if _, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), peerHost, remote.Origin{ID: "h-mac"}, []string{"list-agents"}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(r.streamArgs, "--from-host") || !slices.Contains(r.streamArgs, "h-mac") {
		t.Fatalf("run args %q", r.streamArgs)
	}
}

func TestPeerPassesTheMessageIDOnlyWhenSet(t *testing.T) {
	for id, want := range map[string]bool{"m-1": true, "": false} {
		r := newPeerRunner(t, rule{out: remote.EncodeReply(remote.Reply{}, 10)}, ran(fixture(t, "remote_run.json"), nil))
		if _, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), peerHost, remote.Origin{Host: "mac", MessageID: id}, []string{"list-agents"}); err != nil {
			t.Fatal(err)
		}
		i := slices.Index(r.streamArgs, "--message-id")
		if got := i >= 0 && r.streamArgs[i+1] == id && i < slices.Index(r.streamArgs, "list-agents"); got != want {
			t.Errorf("MessageID %q: --message-id passed before the command = %v, want %v: %q", id, got, want, r.streamArgs)
		}
	}
}

// A reply of limits.remote_reply_bytes of control characters escapes to about
// six times that on the line capture must return whole.
func TestPeerReadsAWholeEscapedReplyAtTheLimit(t *testing.T) {
	limit := 1 << 20
	want := remote.Reply{Stdout: strings.Repeat("\x01", limit)}
	line := remote.EncodeReply(want, limit)
	if len(line) < 6*limit {
		t.Fatalf("line is %d bytes, want at least %d", len(line), 6*limit)
	}
	r := newPeerRunner(t, rule{out: line + "\n"}, ran(fixture(t, "remote_run.json"), nil))
	got, err := Peer{Run: r, Session: "rex-agents"}.Call(context.Background(), peerHost, remote.Origin{Host: "mac"}, []string{"capture-pane", "-w", "w"})
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("reply stdout is %d bytes, want %d", len(got.Stdout), len(want.Stdout))
	}
}

func TestListedAreTheHostListsLabelsWithTheirEndpoints(t *testing.T) {
	r := &scripted{rules: []rule{{has: []string{"hosts", "list", "--json"}, out: fixture(t, "hosts_list.json")}}}
	got, err := Peer{Run: r}.Listed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, l := range got {
		labels = append(labels, l.Label)
	}
	if want := []string{"Studio", "box.example.ts.net"}; !slices.Equal(labels, want) || len(got[0].Endpoints) == 0 {
		t.Fatalf("Listed = %+v, want labels %q with endpoints", got, want)
	}
}

func TestIdentifyReadsTheServerStatusOfThatServerOrOwn(t *testing.T) {
	r := &scripted{rules: []rule{{has: []string{"server", "status"}, out: `{"host_id":"h","instance_id":"i"}`}}}
	for _, server := range []string{"", "mac"} {
		got, err := Peer{Run: r}.Identify(context.Background(), server)
		if err != nil || got != (backend.ServerID{Host: "h", Instance: "i"}) {
			t.Fatalf("%q: %+v %v", server, got, err)
		}
	}
	if slices.Contains(r.calls[0].args, "-S") || !slices.Contains(r.calls[1].args, "-S") {
		t.Fatalf("calls %v", r.calls)
	}
}

func TestPeerWantingAnIDChecksItAndFindsTheSessionInOneScript(t *testing.T) {
	r := &peerRunner{
		scripted: &scripted{rules: []rule{
			{has: []string{"do", "-", "--json"}, out: `{"host_id":"h-box","instance_id":"i","session":"` + lowSession + `"}`},
			{has: []string{"capture"}, out: remote.EncodeReply(remote.Reply{}, 10)},
			{has: []string{"block", "close"}},
		}},
		stream: ran(fixture(t, "remote_run.json"), nil),
	}
	to := peerHost
	to.ID, to.Check = "h-box", remote.CheckID
	if _, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), to, remote.Origin{Host: "mac"}, []string{"list-agents"}); err != nil {
		t.Fatal(err)
	}
	var script call
	for _, c := range r.calls {
		if slices.Contains(c.args, "do") {
			script = c
		}
	}
	if !strings.Contains(script.stdin, "server.status") || !slices.Contains(script.args, `{"label":"rex-agents","want":"h-box"}`) {
		t.Fatalf("script call %+v", script)
	}
	if i := slices.Index(r.streamArgs, "-s"); i < 0 || r.streamArgs[i+1] != lowSession {
		t.Errorf("run args = %q, want -s %s", r.streamArgs, lowSession)
	}
	for _, c := range r.calls {
		if slices.Contains(c.args, "ls") || slices.Contains(c.args, "new") {
			t.Errorf("the session was looked for apart from the check: %q", c.args)
		}
	}
}

func TestPeerWantingAnIDRunsNothingWhenTheServerIsAnotherMachine(t *testing.T) {
	r := &peerRunner{
		scripted: &scripted{rules: []rule{
			{has: []string{"do", "-", "--json"}, out: `{"host_id":"h-other","instance_id":"i","other":true}`},
		}},
		stream: ran(fixture(t, "remote_run.json"), nil),
	}
	to := peerHost
	to.ID, to.Check = "h-box", remote.CheckID
	_, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), to, remote.Origin{Host: "mac"}, []string{"list-agents"})
	if !errors.Is(err, remote.ErrOtherMachine) || errors.Is(err, remote.ErrUnreachable) {
		t.Fatalf("err %v", err)
	}
	if r.streamArgs != nil {
		t.Fatalf("a command was started: %q", r.streamArgs)
	}
}

func TestPeerWantingAnIDIsUnreachableWhenTheServerCannotSayWhichMachineItIs(t *testing.T) {
	r := &peerRunner{
		scripted: &scripted{rules: []rule{
			{has: []string{"do", "-", "--json"}, out: `{"status_error":"timed out"}`},
		}},
		stream: ran(fixture(t, "remote_run.json"), nil),
	}
	to := peerHost
	to.ID, to.Check = "h-box", remote.CheckID
	_, err := (Peer{Run: r, Session: "rex-agents"}).Call(context.Background(), to, remote.Origin{Host: "mac"}, []string{"list-agents"})
	if !errors.Is(err, remote.ErrUnreachable) || errors.Is(err, remote.ErrOtherMachine) || !strings.Contains(err.Error(), "server.status: timed out") {
		t.Fatalf("err %v", err)
	}
	if r.streamArgs != nil {
		t.Fatalf("a command was started: %q", r.streamArgs)
	}
}

func TestSessionScriptAnswers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		fails  map[string]string
		want   string
	}{
		{"the wanted machine", `{"host_id":"h-box","instance_id":"i"}`, nil, `{"host_id":"h-box","instance_id":"i","session":"session:s"}`},
		{"another machine", `{"host_id":"h-other","instance_id":"i"}`, nil, `{"host_id":"h-other","instance_id":"i","other":true}`},
		{"ids not read", "", map[string]string{"server.status": "timed out"}, `{"status_error":"timed out"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &luaRex{t: t, serverStatus: tc.status, fails: tc.fails}
			out, err := r.Run(context.Background(), sessionScript, "do", "-", "--json", "--args", `{"want":"h-box","label":"work"}`)
			if err != nil || string(out) != tc.want {
				t.Fatalf("%s %v, want %s", out, err, tc.want)
			}
		})
	}
}
