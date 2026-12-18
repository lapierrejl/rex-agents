package rex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// luaRex is a Runner that runs `rex do -` scripts under gopher-lua against one
// session with one tab holding one pane, and answers the other commands.
type luaRex struct {
	t *testing.T
	// records are what each program_status call returns, the last one repeating.
	records   []string
	screen    string
	formatErr string
	// rows is what size returns; 0 is 200.
	rows int
	// sessions is the views by session id, in order of id; nil is one pane.
	sessions map[string]string
	// fails is the error a call gives, by method and then block or session id.
	fails map[string]string
	calls []string
	// serverStatus is what server.status returns; empty is no ids.
	serverStatus string
}

func (r *luaRex) Stream(context.Context, ...string) (Stream, error) {
	return nil, errors.New("no stream")
}

func (r *luaRex) status() string {
	out := r.records[0]
	if len(r.records) > 1 {
		r.records = r.records[1:]
	}
	return out
}

func (r *luaRex) Run(_ context.Context, stdin string, args ...string) ([]byte, error) {
	switch {
	case args[0] == "do":
		return r.script(stdin, args[len(args)-1])
	case args[0] == "capture":
		r.calls = append(r.calls, "capture")
		return []byte(r.screen), nil
	case slices.Contains(args, "size"):
		return []byte(`{"rows":200}`), nil
	case slices.Contains(args, "program_status"):
		r.calls = append(r.calls, "program_status")
		return []byte(r.status()), nil
	}
	return nil, errors.New("unexpected " + strings.Join(args, " "))
}

func (r *luaRex) script(src, argJSON string) ([]byte, error) {
	L := lua.NewState()
	defer L.Close()
	decode := func(s string) lua.LValue {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			r.t.Fatal(err)
		}
		return toLua(L, v)
	}
	call := L.NewFunction(func(L *lua.LState) int {
		views := r.sessions
		if views == nil {
			views = map[string]string{"session:s": `{"windows":[{"window_id":"window:w","label":"agents","layers":[{"blocks":[{"block_id":"block:p","label":"worker"}]}]}]}`}
		}
		switch L.CheckString(1) {
		case "session.list":
			var list []any
			for _, id := range slices.Sorted(maps.Keys(views)) {
				list = append(list, map[string]any{"session_id": id, "label": "work"})
			}
			L.Push(toLua(L, map[string]any{"sessions": list}))
		case "session.view":
			id := L.CheckTable(2).RawGetString("session_id").String()
			if e := r.fails["session.view "+id]; e != "" {
				L.Push(lua.LNil)
				L.Push(lua.LString(e))
				return 2
			}
			L.Push(decode(views[id]))
		case "server.status":
			if e := r.fails["server.status"]; e != "" {
				L.Push(lua.LNil)
				L.Push(lua.LString(e))
				return 2
			}
			status := r.serverStatus
			if status == "" {
				status = `{}`
			}
			L.Push(decode(status))
		default:
			L.Push(decode(`{}`))
		}
		return 1
	})
	block := L.NewTable()
	L.SetField(block, "call", L.NewFunction(func(L *lua.LState) int {
		method := L.CheckString(2)
		r.calls = append(r.calls, method)
		if e := r.fails[method+" "+L.CheckTable(3).RawGetString("block_id").String()]; e != "" {
			L.Push(lua.LNil)
			L.Push(lua.LString(e))
			return 2
		}
		switch method {
		case "program_status":
			L.Push(decode(r.status()))
		case "size":
			rows := r.rows
			if rows == 0 {
				rows = 200
			}
			L.Push(toLua(L, map[string]any{"rows": float64(rows)}))
		case "process":
			L.Push(decode(`{"foreground":{"pid":7,"name":"claude","cwd":"/w/repo"}}`))
		case "title":
			L.Push(decode(`{"title":"✳ Fix it","owner":{"pid":7,"name":"claude"}}`))
		case "format":
			if r.formatErr != "" {
				L.Push(lua.LNil)
				L.Push(lua.LString(r.formatErr))
				return 2
			}
			t := L.NewTable()
			L.SetField(t, "content", lua.LString(r.screen))
			L.Push(t)
		}
		return 1
	}))
	rex := L.NewTable()
	L.SetField(rex, "call", call)
	L.SetField(rex, "block", block)
	L.SetField(rex, "args", decode(argJSON))
	L.SetGlobal("rex", rex)
	if err := L.DoString(src); err != nil {
		return nil, err
	}
	return json.Marshal(fromLua(L.Get(-1)))
}

func toLua(L *lua.LState, v any) lua.LValue {
	switch v := v.(type) {
	case string:
		return lua.LString(v)
	case float64:
		return lua.LNumber(v)
	case bool:
		return lua.LBool(v)
	case []any:
		t := L.NewTable()
		for _, x := range v {
			t.Append(toLua(L, x))
		}
		return t
	case map[string]any:
		t := L.NewTable()
		for k, x := range v {
			L.SetField(t, k, toLua(L, x))
		}
		return t
	}
	return lua.LNil
}

func fromLua(v lua.LValue) any {
	switch v := v.(type) {
	case lua.LString:
		return string(v)
	case lua.LNumber:
		return float64(v)
	case lua.LBool:
		return bool(v)
	case *lua.LTable:
		if v.Len() > 0 {
			var out []any
			for i := 1; i <= v.Len(); i++ {
				out = append(out, fromLua(v.RawGetInt(i)))
			}
			return out
		}
		out := map[string]any{}
		v.ForEach(func(k, x lua.LValue) { out[k.String()] = fromLua(x) })
		return out
	}
	return nil
}

func oneRecord(state, at string) string {
	return `{"records":[{"state":"` + state + `","app":"claude-code","updated_at":"` + at + `"}]}`
}

func snapshotOf(t *testing.T, r *luaRex) []backend.PaneSnapshot {
	t.Helper()
	r.t = t
	got, err := New(r, testOptions, func(string) string { return "" }).Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	return got.Panes
}

func TestSnapshotReadsTheScreenBetweenTwoReadsOfTheRecords(t *testing.T) {
	for _, tc := range []struct {
		state string
		want  []string
	}{
		{"blocked", []string{"program_status", "size", "format", "program_status", "process", "title"}},
		{"working", []string{"program_status", "process", "title"}},
	} {
		r := &luaRex{records: []string{oneRecord(tc.state, "2026-01-01T10:00:00Z")}, screen: "Proceed?"}
		snapshotOf(t, r)
		if !reflect.DeepEqual(r.calls, tc.want) {
			t.Errorf("%s: calls %q, want %q", tc.state, r.calls, tc.want)
		}
	}
}

func TestSnapshotFacts(t *testing.T) {
	r := &luaRex{records: []string{oneRecord("working", "2026-01-01T10:00:00Z")}}
	got := snapshotOf(t, r)
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	s := got[0]
	want := backend.PaneInfo{Ref: backend.PaneRef{Host: "local", Session: "session:s", Pane: "block:p"}, Label: "worker", TabLabel: "agents"}
	if s.PaneInfo != want || s.TabID != "window:w" || s.SessionLabel != "work" || s.FgPID != 7 || s.FgName != "claude" || s.Title != "✳ Fix it" || s.Cwd != "/w/repo" || s.Status.State != "working" {
		t.Fatalf("%+v", s)
	}
}

func TestSnapshotListsAPaneThatCannotSayItsTitle(t *testing.T) {
	r := &luaRex{records: []string{oneRecord("working", "2026-01-01T10:00:00Z")}, fails: map[string]string{"title block:p": "status=400"}}
	got := snapshotOf(t, r)
	if len(got) != 1 || got[0].Title != "" || got[0].FgName != "claude" {
		t.Fatalf("%+v", got)
	}
}

func TestSnapshotLeavesOutAPaneWithNoRecord(t *testing.T) {
	if got := snapshotOf(t, &luaRex{records: []string{`{"records":[]}`}}); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestSnapshotOfAnIDThatIsGone(t *testing.T) {
	r := &luaRex{t: t, records: []string{oneRecord("working", "2026-01-01T10:00:00Z")}}
	_, err := New(r, testOptions, func(string) string { return "" }).Snapshot(context.Background(), "block:other")
	if !errors.Is(err, backend.ErrNoPane) {
		t.Fatalf("%v", err)
	}
}

func TestSnapshotOfAPromptReplacedAfterItsScreenWasReadHasAnotherID(t *testing.T) {
	reg, err := agent.NewRegistry(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	claude, _ := reg.ByName("claude")
	screen, err := os.ReadFile("../../agent/testdata/claude_permission.vt")
	if err != nil {
		t.Fatal(err)
	}
	id := func(records ...string) string {
		s := snapshotOf(t, &luaRex{records: records, screen: string(screen)})[0]
		p, ok := claude.Prompt(s.Status, s.Screen)
		if !ok {
			t.Fatal("the fixture shows no prompt")
		}
		return p.ID
	}
	before, after := oneRecord("blocked", "2026-01-01T10:00:00Z"), oneRecord("blocked", "2026-01-01T10:00:05Z")
	if id(before, after) == id(before) {
		t.Fatal("the id is the replaced prompt's")
	}
	if id(before, after) != id(after) {
		t.Fatal("the id is not the later record's")
	}
}

func TestSnapshotTakesTheRecordStatusWouldTake(t *testing.T) {
	out := `{"records":[{"state":"idle","app":"a","updated_at":"2026-01-01T10:00:09Z"},{"id":"x/y","state":"blocked","app":"a","updated_at":"2026-01-01T10:00:05Z"},{"state":"working","app":"a","updated_at":"2026-01-01T10:00:07Z"}]}`
	got := snapshotOf(t, &luaRex{records: []string{out}, screen: "trust?"})
	if got[0].Status.State != "blocked" || got[0].Status.ID != "x/y" {
		t.Fatalf("%+v", got[0].Status)
	}
}

func TestSnapshotOfAScreenTooLargeCapturesThenReadsTheRecord(t *testing.T) {
	r := &luaRex{
		records:   []string{oneRecord("blocked", "2026-01-01T10:00:00Z"), oneRecord("blocked", "2026-01-01T10:00:01Z"), oneRecord("blocked", "2026-01-01T10:00:07Z")},
		screen:    "Proceed?",
		formatErr: "block call failed (status=413 code=too_large)",
	}
	got := snapshotOf(t, r)
	want := []string{"program_status", "size", "format", "program_status", "process", "title", "capture", "program_status"}
	if !reflect.DeepEqual(r.calls, want) {
		t.Fatalf("calls %q, want %q", r.calls, want)
	}
	if got[0].Screen.Text() != "Proceed?" || got[0].Status.UpdatedAt.Second() != 7 {
		t.Fatalf("%q %+v", got[0].Screen.Text(), got[0].Status)
	}
}

func TestSnapshotFailsRatherThanLeaveOutAPaneItCouldNotRead(t *testing.T) {
	r := &luaRex{t: t, records: []string{oneRecord("blocked", "2026-01-01T10:00:00Z")}, formatErr: "unknown format (status=400 code=bad_request)"}
	got, err := New(r, testOptions, func(string) string { return "" }).Snapshot(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "unknown format") {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestEveryCallToANamedServerCarriesIt(t *testing.T) {
	s := &scripted{rules: []rule{
		{has: []string{"do"}, out: `{"panes":{}}`},
		{has: []string{"program_status"}, out: `{"records":[]}`},
		{has: []string{"process"}, out: fixture(t, "process.json")},
		{has: []string{"size"}, out: `{"rows":24}`},
		{has: []string{"capture"}, out: fixture(t, "cap_dim.vt")},
		{has: []string{"window", "new"}, out: `{"window_id":"window:w","block_ids":["block:n"]}`},
		{has: []string{"window", "ls"}, out: `{"windows":[]}`},
		{has: []string{"session", "ls"}, out: `{"sessions":[]}`},
		{out: ""},
	}}
	b := newBackend(s).Server("far")
	ctx := context.Background()
	b.Snapshot(ctx, "")
	b.ListPanes(ctx)
	b.Status(ctx, pane)
	b.Foreground(ctx, pane)
	b.Capture(ctx, pane)
	b.SendKey(ctx, pane, "enter")
	b.Focus(ctx, pane)
	b.CreatePane(ctx, backend.PaneSpec{Session: sess, TabLabel: "t", Argv: []string{"true"}})
	if len(s.calls) < 9 {
		t.Fatalf("%d calls", len(s.calls))
	}
	for _, c := range s.calls {
		if len(c.args) < 2 || c.args[0] != "-S" || c.args[1] != "far" {
			t.Errorf("no -S far on %v", c.args)
		}
	}
}

func TestSnapshotLeavesOutWhatClosedOrIsNotATerminal(t *testing.T) {
	const gone = "block call failed (status=404 code=not_found)"
	view := func(blocks string) string {
		return `{"windows":[{"window_id":"window:w","label":"agents","layers":[{"blocks":[` + blocks + `]}]}]}`
	}
	for _, tc := range []struct {
		name  string
		fails map[string]string
	}{
		{"closed before its records were read", map[string]string{"program_status block:x": gone}},
		{"closed after its records were read", map[string]string{"process block:x": gone}},
		{"not a terminal", map[string]string{"program_status block:x": "not a terminal (status=400 code=bad_request)"}},
		{"its session closed", map[string]string{"session.view session:a": "session (status=404 code=not_found)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &luaRex{
				records: []string{oneRecord("idle", "2026-01-01T10:00:00Z")},
				sessions: map[string]string{
					"session:a": view(`{"block_id":"block:x"}`),
					"session:b": view(`{"block_id":"block:p"}`),
				},
				fails: tc.fails,
			}
			got := snapshotOf(t, r)
			if len(got) != 1 || got[0].Ref.Pane != "block:p" {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestSnapshotScreenIsTheVisibleRows(t *testing.T) {
	r := &luaRex{records: []string{oneRecord("blocked", "2026-01-01T10:00:00Z")}, rows: 2, screen: "Delete everything?\r\nProceed?\r\n1. Yes"}
	if got := snapshotOf(t, r)[0].Screen.Text(); got != "Proceed?\n1. Yes" {
		t.Fatalf("%q", got)
	}
}

func TestSnapshotNamesTheServerItReadFrom(t *testing.T) {
	r := &luaRex{t: t, records: []string{`{"records":[]}`}, serverStatus: `{"host_id":"h-1","instance_id":"i-1"}`}
	got, err := New(r, testOptions, func(string) string { return "" }).Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if want := (backend.ServerID{Host: "h-1", Instance: "i-1"}); got.Server != want {
		t.Fatalf("server %+v, want %+v", got.Server, want)
	}
}

func TestSnapshotOfAServerWithNoStateDirectoryHasNoHostID(t *testing.T) {
	r := &luaRex{t: t, records: []string{`{"records":[]}`}, serverStatus: `{"instance_id":"i-1"}`}
	got, err := New(r, testOptions, func(string) string { return "" }).Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Server.Host != "" || got.Server.Instance != "i-1" {
		t.Fatalf("server %+v", got.Server)
	}
}

func TestSnapshotOfAServerWithNoServerStatusIsAMachineWithNoID(t *testing.T) {
	r := &luaRex{t: t, records: []string{`{"records":[]}`}, fails: map[string]string{"server.status": "unknown method"}}
	got, err := New(r, testOptions, func(string) string { return "" }).Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Server != (backend.ServerID{}) {
		t.Fatalf("server %+v", got.Server)
	}
}
