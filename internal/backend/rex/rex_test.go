package rex

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

type call struct {
	args  []string
	stdin string
}

// scripted answers a command by the first rule whose words all appear in it.
type scripted struct {
	rules []rule
	calls []call
	// stream is what Stream returns; streamErr is its Err().
	stream    string
	streamErr error
}

type fakeStream struct {
	io.Reader
	err error
}

func (f fakeStream) Close() error { return nil }
func (f fakeStream) Err() error   { return f.err }

type rule struct {
	has []string
	out string
	err error
}

func (s *scripted) Run(_ context.Context, stdin string, args ...string) ([]byte, error) {
	s.calls = append(s.calls, call{args, stdin})
	joined := " " + strings.Join(args, " ") + " "
outer:
	for _, r := range s.rules {
		for _, w := range r.has {
			if !strings.Contains(joined, " "+w+" ") {
				continue outer
			}
		}
		return []byte(r.out), r.err
	}
	return nil, errors.New("no rule for " + joined)
}

func (s *scripted) Stream(context.Context, ...string) (Stream, error) {
	return fakeStream{bytes.NewReader([]byte(s.stream)), s.streamErr}, nil
}

const sess, blk = "session:01a25247-197e-7bb8-bfc5-8de99e34e8d7", "block:01a25247-d7fe-7772-aa79-0f650245ed50"

var pane = backend.PaneRef{Host: "local", Session: sess, Pane: blk}

var testOptions = Options{
	Split: "right", Urgent: []string{"blocked", "error"}, EventBuffer: 64, EventLineBytes: 1 << 20,
	Locker: noLock{}, Tabs: NoTabs{}, OnError: func(error) {},
}

type noLock struct{}

func (noLock) Lock(context.Context, string) (func(), error) { return func() {}, nil }

func newBackend(s *scripted) *Backend {
	return New(s, testOptions, func(string) string { return "" })
}

func TestStatusFromRecordedOutput(t *testing.T) {
	for _, c := range []struct {
		file, state, kind, app, msg string
		pid                         int
	}{
		{"status_working.json", "working", "", "probe", "hi", 17084},
		{"status_blocked.json", "blocked", "permission", "probe", "trust this folder", 17084},
		{"claude_trust_status.json", "blocked", "permission", "claude-code", "trust this folder", 29801},
		// Codex reports under the child id startup/trust, with no root record.
		{"codex_start_status.json", "blocked", "permission", "codex", "", 42787},
		{"omp_start_status.json", "idle", "", "omp", "", 42905},
	} {
		s := &scripted{rules: []rule{{has: []string{"program_status"}, out: fixture(t, c.file)}}}
		rec, err := newBackend(s).Status(context.Background(), pane)
		if err != nil || rec == nil {
			t.Fatalf("%s: %v %v", c.file, rec, err)
		}
		if rec.State != c.state || rec.Kind != c.kind || rec.App != c.app || rec.Msg != c.msg || rec.OwnerPID != c.pid || rec.UpdatedAt.IsZero() {
			t.Errorf("%s: %+v", c.file, rec)
		}
	}
}

func TestStatusNoRecordIsNil(t *testing.T) {
	s := &scripted{rules: []rule{{has: []string{"program_status"}, out: `{"records":[]}`}}}
	rec, err := newBackend(s).Status(context.Background(), pane)
	if rec != nil || err != nil {
		t.Fatalf("%v %v", rec, err)
	}
}

func TestStatusPicksTheNewestRecord(t *testing.T) {
	out := `{"records":[{"state":"idle","app":"a","updated_at":"2026-12-07T10:00:00Z"},{"id":"x/y","state":"blocked","app":"a","updated_at":"2026-12-07T10:00:05Z"}]}`
	s := &scripted{rules: []rule{{has: []string{"program_status"}, out: out}}}
	rec, _ := newBackend(s).Status(context.Background(), pane)
	if rec.State != "blocked" {
		t.Fatalf("%+v", rec)
	}
}

func TestEveryBlockCallCarriesTheSession(t *testing.T) {
	s := &scripted{rules: []rule{
		{has: []string{"program_status"}, out: `{"records":[]}`},
		{has: []string{"process"}, out: fixture(t, "process.json")},
		{has: []string{"size"}, out: `{"rows":24}`},
		{has: []string{"capture"}, out: fixture(t, "cap_dim.vt")},
		{out: ""},
	}}
	b := newBackend(s)
	ctx := context.Background()
	b.Status(ctx, pane)
	b.Foreground(ctx, pane)
	b.Capture(ctx, pane)
	b.SendText(ctx, pane, "hello")
	b.SendKey(ctx, pane, "enter")
	b.ClosePane(ctx, pane)
	if len(s.calls) != 7 {
		t.Fatalf("%d calls", len(s.calls))
	}
	for _, c := range s.calls {
		j := " " + strings.Join(c.args, " ") + " "
		if !strings.Contains(j, " -s "+sess+" ") {
			t.Errorf("no session on %v", c.args)
		}
		if !strings.Contains(j, blk+" ") {
			t.Errorf("no block on %v", c.args)
		}
	}
	if s.calls[4].stdin != "hello" {
		t.Errorf("text must go through stdin, got %q", s.calls[4].stdin)
	}
}

func TestSendKeySendsSeveralKeysInOneCallInOrder(t *testing.T) {
	s := &scripted{rules: []rule{{out: ""}}}
	if err := newBackend(s).SendKey(context.Background(), pane, "escape", "ctrl+c"); err != nil {
		t.Fatal(err)
	}
	if len(s.calls) != 1 {
		t.Fatalf("%d calls", len(s.calls))
	}
	if args := s.calls[0].args; !reflect.DeepEqual(args[len(args)-2:], []string{"escape", "ctrl+c"}) {
		t.Fatalf("args %v", args)
	}
}

func TestForegroundFromRecordedProcess(t *testing.T) {
	s := &scripted{rules: []rule{{has: []string{"process"}, out: fixture(t, "process.json")}}}
	pid, name, err := newBackend(s).Foreground(context.Background(), pane)
	if err != nil || pid != 17084 || name != "sleep" {
		t.Fatalf("%d %q %v", pid, name, err)
	}
	s = &scripted{rules: []rule{{has: []string{"process"}, out: `{"foreground":null}`}}}
	if pid, _, _ := newBackend(s).Foreground(context.Background(), pane); pid != 0 {
		t.Fatal("no foreground must read as pid 0")
	}
}

func TestNotFoundExitMeansNoPane(t *testing.T) {
	s := &scripted{rules: []rule{{err: &ExitError{Code: 3, Stderr: "not found"}}}}
	_, err := newBackend(s).Status(context.Background(), pane)
	if !errors.Is(err, backend.ErrNoPane) {
		t.Fatalf("%v", err)
	}
	s = &scripted{rules: []rule{{err: &ExitError{Code: 1, Stderr: "boom"}}}}
	if _, err := newBackend(s).Status(context.Background(), pane); errors.Is(err, backend.ErrNoPane) {
		t.Fatal("only exit 3 means the pane is gone")
	}
}

func listing(t *testing.T) *scripted {
	return &scripted{rules: []rule{
		{has: []string{"session", "ls"}, out: `{"sessions":[{"session_id":"` + sess + `","label":"x"}]}`},
		{has: []string{"window", "ls"}, out: fixture(t, "window_ls.json")},
	}}
}

func TestListAndResolve(t *testing.T) {
	b := newBackend(listing(t))
	panes, err := b.ListPanes(context.Background())
	if err != nil || len(panes) == 0 {
		t.Fatalf("%v %v", panes, err)
	}
	first := panes[0]
	if first.Ref.Session != sess || first.TabLabel == "" || first.Label == "" {
		t.Fatalf("%+v", first)
	}
	suffix := first.Ref.Pane[len(first.Ref.Pane)-8:]
	for _, q := range []string{first.Ref.Pane, suffix} {
		got, err := b.Resolve(context.Background(), q)
		if err != nil || got != first.Ref {
			t.Errorf("Resolve(%q) = %v, %v", q, got, err)
		}
	}
	if _, err := b.Resolve(context.Background(), "no-such-label"); !errors.Is(err, backend.ErrNoPane) {
		t.Fatalf("%v", err)
	}
}

func TestResolveRefusesAnAmbiguousLabel(t *testing.T) {
	two := `{"windows":[{"window_id":"w","label":"agents","layers":[{"blocks":[{"block_id":"block:a","label":"dup"},{"block_id":"block:b","label":"dup"}]}]}]}`
	s := &scripted{rules: []rule{
		{has: []string{"session", "ls"}, out: `{"sessions":[{"session_id":"` + sess + `"}]}`},
		{has: []string{"window", "ls"}, out: two},
	}}
	if _, err := newBackend(s).Resolve(context.Background(), "dup"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("%v", err)
	}
}

func TestCreatePaneSplitsBesideTheTabsLastPane(t *testing.T) {
	view := `{"windows":[{"window_id":"w1","label":"agents","layers":[{"blocks":[{"block_id":"block:a","label":"one"},{"block_id":"block:b","label":"two"}]}]}]}`
	s := &scripted{rules: []rule{
		{has: []string{"window", "ls"}, out: view},
		{has: []string{"run"}, out: `{"block_ids":["block:new"]}`},
	}}
	ref, err := newBackend(s).CreatePane(context.Background(), backend.PaneSpec{
		Session: sess, TabLabel: "agents", Label: "tkt-1", Cwd: "/work/p", Argv: []string{"claude", "--model", "x"},
		Env: map[string]string{"B": "2", "A": "1"},
	})
	if err != nil || ref.Pane != "block:new" || ref.Session != sess {
		t.Fatalf("%v %v", ref, err)
	}
	got := strings.Join(s.calls[1].args, " ")
	want := "run -s " + sess + " -b block:b --split right --focus=false --label tkt-1 --json --cwd /work/p --env A=1 --env B=2 -- claude --model x"
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}

func TestCreatePaneInANewTabStartsTheCommandInIt(t *testing.T) {
	s := &scripted{rules: []rule{
		{has: []string{"window", "ls"}, out: `{"windows":[]}`},
		{has: []string{"window", "new"}, out: `{"window_id":"w","block_ids":["block:first"]}`},
		{has: []string{"rename"}, out: ""},
	}}
	ref, err := newBackend(s).CreatePane(context.Background(), backend.PaneSpec{
		Session: sess, TabLabel: "agents", Label: "tkt-1", Argv: []string{"omp"},
	})
	if err != nil || ref.Pane != "block:first" {
		t.Fatalf("%v %v", ref, err)
	}
	if got := strings.Join(s.calls[1].args, " "); got != "window new agents -s "+sess+" --focus=false --json -- omp" {
		t.Fatal(got)
	}
	if got := strings.Join(s.calls[2].args, " "); got != "block rename -s "+sess+" block:first tkt-1" {
		t.Fatal(got)
	}
}

func TestSelfNeedsRexBlockAndReportsAnUnreachableServer(t *testing.T) {
	ctx := context.Background()
	s := &scripted{rules: []rule{{has: []string{"whoami"}, out: `{"session_id":"` + sess + `","block_id":"` + blk + `"}`}}}
	if _, ok, err := newBackend(s).Self(ctx); ok || err != nil {
		t.Fatalf("no REX_BLOCK means not in a pane, with no error: %v %v", ok, err)
	}
	env := func(k string) string { return map[string]string{"REX_BLOCK": blk}[k] }
	got, ok, err := New(s, testOptions, env).Self(ctx)
	if err != nil || !ok || got != pane {
		t.Fatalf("%v %v %v", got, ok, err)
	}
	down := &scripted{rules: []rule{{has: []string{"whoami"}, err: &ExitError{Code: 1, Stderr: "connection refused"}}}}
	if _, ok, err := New(down, testOptions, env).Self(ctx); ok || err == nil {
		t.Fatalf("a dead server must be an error, not 'not in a pane': %v %v", ok, err)
	}
}

func TestEventsDecodeRecordedStream(t *testing.T) {
	s := &scripted{stream: fixture(t, "events.jsonl")}
	ch, err := newBackend(s).Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var kinds []backend.EventKind
	var states []string
	for ev := range ch {
		kinds = append(kinds, ev.Kind)
		if ev.Kind == backend.Disconnected && ev.Err == nil {
			t.Error("Disconnected must say why")
		}
		if ev.Kind == backend.StatusChanged && ev.Status != nil {
			states = append(states, ev.Status.State)
		}
	}
	if strings.Join(states, ",") != "working,blocked" {
		t.Errorf("states %v", states)
	}
	count := map[backend.EventKind]int{}
	for _, k := range kinds {
		count[k]++
	}
	if count[backend.PaneClosed] != 1 || count[backend.ProcessChanged] == 0 || count[backend.Disconnected] != 1 {
		t.Errorf("kinds %v", count)
	}
	if kinds[len(kinds)-1] != backend.Disconnected {
		t.Error("Disconnected must come last")
	}
}

func TestStatusReportsABlockedRecordOverANewerOne(t *testing.T) {
	// A blocked root record and a newer child that is done: typing into it
	// would hit the prompt.
	out := `{"records":[
	  {"state":"blocked","kind":"permission","app":"a","updated_at":"2026-12-07T10:00:00Z"},
	  {"id":"sub/1","state":"done","app":"a","updated_at":"2026-12-07T10:00:09Z"}]}`
	s := &scripted{rules: []rule{{has: []string{"program_status"}, out: out}}}
	rec, _ := newBackend(s).Status(context.Background(), pane)
	if rec.State != "blocked" {
		t.Fatalf("%+v", rec)
	}
	// Two urgent records: the newer one.
	out = `{"records":[
	  {"state":"blocked","app":"a","updated_at":"2026-12-07T10:00:00Z"},
	  {"id":"x","state":"error","app":"a","updated_at":"2026-12-07T10:00:05Z"},
	  {"id":"y","state":"idle","app":"a","updated_at":"2026-12-07T10:00:09Z"}]}`
	s = &scripted{rules: []rule{{has: []string{"program_status"}, out: out}}}
	if rec, _ := newBackend(s).Status(context.Background(), pane); rec.State != "error" {
		t.Fatalf("%+v", rec)
	}
	// The urgent set is config, not a literal.
	opt := testOptions
	opt.Urgent = []string{"waiting"}
	out = `{"records":[{"state":"waiting","app":"a","updated_at":"2026-12-07T10:00:00Z"},{"id":"x","state":"blocked","app":"a","updated_at":"2026-12-07T10:00:09Z"}]}`
	s = &scripted{rules: []rule{{has: []string{"program_status"}, out: out}}}
	if rec, _ := New(s, opt, func(string) string { return "" }).Status(context.Background(), pane); rec.State != "waiting" {
		t.Fatalf("%+v", rec)
	}
}

func TestCaptureIsTheVisibleRowsNotTheScrollback(t *testing.T) {
	// "Not logged in" scrolled off; the screen is the last 3 rows.
	history := "Not logged in\r\nold 1\r\nold 2\r\nrow a\r\nrow b\r\n❯ \r\n"
	s := &scripted{rules: []rule{
		{has: []string{"size"}, out: `{"rows":3}`},
		{has: []string{"capture"}, out: history},
	}}
	b := newBackend(s)
	screen, err := b.Capture(context.Background(), pane)
	if err != nil || screen.Text() != "row a\nrow b\n❯" {
		t.Fatalf("%q %v", screen.Text(), err)
	}
	for _, a := range s.calls[1].args {
		if a == "--trim" {
			t.Fatal("trimming would drop the blank rows that count towards the screen height")
		}
	}
	all, err := b.Scrollback(context.Background(), pane)
	if err != nil || !strings.Contains(all.Text(), "Not logged in") {
		t.Fatalf("%q %v", all.Text(), err)
	}
}

func TestCaptureOfARealScreenKeepsTheBottomRows(t *testing.T) {
	// 24 rows of a real Claude pane; the prompt box is at the bottom.
	s := &scripted{rules: []rule{
		{has: []string{"size"}, out: `{"rows":4}`},
		{has: []string{"capture"}, out: fixture(t, "claude_ready.vt")},
	}}
	screen, _ := newBackend(s).Capture(context.Background(), pane)
	if len(screen.Lines) != 4 || !strings.Contains(screen.Text(), "Try ") {
		t.Fatalf("%d lines:\n%s", len(screen.Lines), screen.Text())
	}
}

func TestListPanesReturnsEveryErrorButAClosedSession(t *testing.T) {
	two := `{"sessions":[{"session_id":"session:a"},{"session_id":"` + sess + `"}]}`
	view := fixture(t, "window_ls.json")
	for _, tc := range []struct {
		name    string
		failure error
		wantErr bool
	}{
		{"closed while listing", &ExitError{Code: 3, Stderr: "not found"}, false},
		{"anything else", &ExitError{Code: 1, Stderr: "boom"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &scripted{rules: []rule{
				{has: []string{"session", "ls"}, out: two},
				{has: []string{"window", "ls", "session:a"}, err: tc.failure},
				{has: []string{"window", "ls"}, out: view},
			}}
			panes, err := newBackend(s).ListPanes(context.Background())
			if (err != nil) != tc.wantErr {
				t.Fatalf("err %v", err)
			}
			if !tc.wantErr && len(panes) == 0 {
				t.Fatal("the other session's panes are lost")
			}
		})
	}
}

func TestCreatePaneRefusesALabelThatLooksLikeAFlag(t *testing.T) {
	s := &scripted{}
	b := newBackend(s)
	for _, spec := range []backend.PaneSpec{
		{Session: sess, TabLabel: "agents", Label: "-h", Argv: []string{"x"}},
		{Session: sess, TabLabel: "-agents", Label: "ok", Argv: []string{"x"}},
	} {
		if _, err := b.CreatePane(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
			t.Errorf("%+v: %v", spec, err)
		}
	}
	if len(s.calls) != 0 {
		t.Fatalf("nothing may be created: %v", s.calls)
	}
}

type recordingLock struct{ held, order []string }

func (l *recordingLock) Lock(_ context.Context, name string) (func(), error) {
	l.held = append(l.held, name)
	l.order = append(l.order, "lock")
	return func() { l.order = append(l.order, "unlock") }, nil
}

func TestTabCreationRunsUnderTheTabLock(t *testing.T) {
	lock := &recordingLock{}
	opt := testOptions
	opt.Locker = lock
	s := &scripted{rules: []rule{
		{has: []string{"window", "ls"}, out: `{"windows":[]}`},
		{has: []string{"window", "new"}, out: `{"window_id":"w","block_ids":["block:first"]}`},
		{has: []string{"rename"}, out: ""},
	}}
	b := New(s, opt, func(string) string { return "" })
	if _, err := b.CreatePane(context.Background(), backend.PaneSpec{Session: sess, TabLabel: "agents", Label: "t", Argv: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	if len(lock.held) != 1 || lock.held[0] != "tab-"+sess+"-agents" || strings.Join(lock.order, ",") != "lock,unlock" {
		t.Fatalf("%v %v", lock.held, lock.order)
	}
	// The lookup happened while the lock was held: the lock was taken first.
	if got := s.calls[0].args[0]; got != "window" {
		t.Fatalf("first call %v", s.calls[0].args)
	}
}

func TestEveryCallerPicksTheFirstTabOfALabel(t *testing.T) {
	view := `{"windows":[
	  {"window_id":"w1","label":"agents","layers":[{"blocks":[{"block_id":"block:a"}]}]},
	  {"window_id":"w2","label":"agents","layers":[{"blocks":[{"block_id":"block:z"}]}]}]}`
	s := &scripted{rules: []rule{
		{has: []string{"window", "ls"}, out: view},
		{has: []string{"run"}, out: `{"block_ids":["block:new"]}`},
	}}
	b := newBackend(s)
	if _, err := b.CreatePane(context.Background(), backend.PaneSpec{Session: sess, TabLabel: "agents", Label: "x", Argv: []string{"c"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(s.calls[len(s.calls)-1].args, " "), "-b block:a ") {
		t.Fatalf("CreatePane split beside %v, want the first tab's pane", s.calls[len(s.calls)-1].args)
	}
}

type tabMemory map[string]string

func (m tabMemory) Tab(_ context.Context, session, label string) (string, error) {
	return m[session+" "+label], nil
}

func (m tabMemory) SetTab(_ context.Context, session, label, id string) error {
	m[session+" "+label] = id
	return nil
}

func TestARenamedTabIsStillUsed(t *testing.T) {
	const agents = `{"window_id":"w1","label":"agents","layers":[{"blocks":[{"block_id":"block:a"}]}]}`
	const renamed = `{"window_id":"w1","label":"busy","layers":[{"blocks":[{"block_id":"block:a"}]}]}`
	const another = `{"window_id":"w2","label":"agents","layers":[{"blocks":[{"block_id":"block:z"}]}]}`
	for _, tc := range []struct{ name, before, after, want string }{
		{"found by its label, then renamed", agents, renamed, "-b block:a "},
		{"made here, then renamed", "", renamed, "-b block:a "},
		{"another tab now has the label", agents, renamed + "," + another, "-b block:z "},
		{"closed", agents, "", "window new agents "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tabs := tabMemory{}
			var last string
			for _, windows := range []string{tc.before, tc.after} {
				s := &scripted{rules: []rule{
					{has: []string{"window", "ls"}, out: `{"windows":[` + windows + `]}`},
					{has: []string{"window", "new"}, out: `{"window_id":"w1","block_ids":["block:a"]}`},
					{has: []string{"block", "rename"}, out: `{}`},
					{has: []string{"run"}, out: `{"block_ids":["block:new"]}`},
				}}
				opt := testOptions
				opt.Tabs = tabs
				b := New(s, opt, func(string) string { return "" })
				if _, err := b.CreatePane(context.Background(), backend.PaneSpec{Session: sess, TabLabel: "agents", Label: "x", Argv: []string{"c"}}); err != nil {
					t.Fatal(err)
				}
				last = ""
				for _, c := range s.calls {
					last += strings.Join(c.args, " ") + " \n"
				}
			}
			if !strings.Contains(last, tc.want) {
				t.Errorf("second start ran:\n%swant %q", last, tc.want)
			}
		})
	}
}

type brokenTabs struct{}

func (brokenTabs) Tab(context.Context, string, string) (string, error) {
	return "", errors.New("unreadable")
}
func (brokenTabs) SetTab(context.Context, string, string, string) error {
	return errors.New("unwritable")
}

func TestAStartSurvivesABrokenTabMemoryAndReportsIt(t *testing.T) {
	s := &scripted{rules: []rule{
		{has: []string{"window", "ls"}, out: `{"windows":[]}`},
		{has: []string{"window", "new"}, out: `{"window_id":"w1","block_ids":["block:a"]}`},
		{has: []string{"block", "rename"}, out: `{}`},
	}}
	reported := 0
	opt := testOptions
	opt.Tabs, opt.OnError = brokenTabs{}, func(error) { reported++ }
	ref, err := New(s, opt, func(string) string { return "" }).CreatePane(context.Background(), backend.PaneSpec{Session: sess, TabLabel: "agents", Label: "x", Argv: []string{"c"}})
	if err != nil || ref.Pane != "block:a" {
		t.Fatalf("CreatePane = %v, %v", ref, err)
	}
	if reported == 0 {
		t.Error("the failure was not reported")
	}
}

func TestEventsDisconnectCarriesTheStreamError(t *testing.T) {
	s := &scripted{stream: "{}\n", streamErr: &ExitError{Code: 1, Stderr: "server went away"}}
	ch, _ := newBackend(s).Events(context.Background())
	ev := <-ch
	if ev.Kind != backend.Disconnected || ev.Err == nil || !strings.Contains(ev.Err.Error(), "server went away") {
		t.Fatalf("%+v", ev)
	}
}

func TestEventsLongLineIsReportedNotDropped(t *testing.T) {
	opt := testOptions
	opt.EventLineBytes = 64
	s := &scripted{stream: strings.Repeat("x", 500) + "\n"}
	ch, _ := New(s, opt, func(string) string { return "" }).Events(context.Background())
	ev := <-ch
	if ev.Kind != backend.Disconnected || ev.Err == nil || !strings.Contains(ev.Err.Error(), "too long") {
		t.Fatalf("%+v", ev)
	}
}
