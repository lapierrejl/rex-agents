package rex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

func writePlain(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func install(t *testing.T, env map[string]string, home, program string) (string, error) {
	t.Helper()
	return installWith(t, env, home, program, nil)
}

func installWith(t *testing.T, env map[string]string, home, program string, saved map[string]string) (string, error) {
	t.Helper()
	m := MenuFile{Getenv: func(k string) string { return env[k] }, Home: func() (string, error) { return home, nil }, Write: writePlain}
	return m.Install(context.Background(), program, "/opt/rex bin/rex", saved)
}

func TestMenusInstallBesideInitLua(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"REX_CONFIG names a file", map[string]string{"REX_CONFIG": dir + "/named/mine.lua", "XDG_CONFIG_HOME": dir + "/xdg"}, dir + "/named/rex-agents.lua"},
		{"XDG_CONFIG_HOME", map[string]string{"XDG_CONFIG_HOME": dir + "/xdg"}, dir + "/xdg/rex/rex-agents.lua"},
		{"neither", nil, dir + "/home/.config/rex/rex-agents.lua"},
	} {
		got, err := install(t, tc.env, dir+"/home", "/bin/rex-agents")
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v", tc.name, got, err)
		}
	}
}

func TestMenusInstallReplacesOnlyItsOwnFile(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"XDG_CONFIG_HOME": dir}
	path, err := install(t, env, "", "/old/rex-agents")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := install(t, env, "", "/new/rex-agents"); err != nil {
		t.Fatalf("over its own file: %v", err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `"/new/rex-agents"`) {
		t.Fatal("its own file was not replaced")
	}
	earlier := "-- Written by `rex-agents menus install`, which replaces this file.\n-- the whole of the menus, as an earlier build wrote them\n"
	if err := os.WriteFile(path, []byte(earlier), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := install(t, env, "", "/new/rex-agents"); err != nil {
		t.Fatalf("over an earlier build's file: %v", err)
	}
	if err := os.WriteFile(path, []byte("-- mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := install(t, env, "", "/new/rex-agents"); err == nil {
		t.Fatal("a file it did not write was accepted")
	}
	if b, _ := os.ReadFile(path); string(b) != "-- mine\n" {
		t.Fatalf("a file it did not write was changed: %q", b)
	}
}

// menuRun drives the installed menus under gopher-lua against a fake rex table.
type menuRun struct {
	t *testing.T
	// answers are what the pickers and inputs return in order: a string, or
	// nil for a cancel. Past the end everything is cancelled.
	answers []any
	// replies answer rex.exec in order; the last repeats.
	replies []execReply
	noExec  bool
	// saved is the environment the menus were installed with.
	saved map[string]string
	// printed replaces what `menus print` does while the config loads: nil
	// prints the menus. noProgram is a program that is not there at that time.
	printed   *execReply
	timedOut  bool
	noProgram bool
	loadEnv   map[string]any

	pickers  [][]string // each picker: its title, then its rows' titles
	rows     []string   // subtitle and detail of each row that has them
	inputs   []string   // each input: its title and starting value
	execs    [][]string
	queued   []string
	starts   [][]string
	pathSeen string
	envs     []map[string]any // the env of each command run or started
	// noStatus makes server.status fail, as when the server in front cannot be read.
	noStatus bool
}

type execReply struct {
	stdout, stderr string
	code           int
}

func ok(stdout string) execReply { return execReply{stdout: stdout} }
func fails(stderr string) execReply {
	return execReply{stderr: stderr, code: 1}
}

func (m *menuRun) run(action string, ctx map[string]any) {
	t := m.t
	t.Helper()
	path, err := installWith(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "", "/opt/rex-agents", m.saved)
	if err != nil {
		t.Fatal(err)
	}
	L := lua.NewState()
	defer L.Close()
	actions := map[string]*lua.LFunction{}
	rex := L.NewTable()
	field := func(tbl *lua.LTable, name string, f lua.LGFunction) { L.SetField(tbl, name, L.NewFunction(f)) }
	field(rex, "action", func(L *lua.LState) int {
		a := L.CheckTable(1)
		actions[a.RawGetString("name").String()] = a.RawGetString("run").(*lua.LFunction)
		return 0
	})
	next := func(L *lua.LState) int {
		if len(m.answers) == 0 || m.answers[0] == nil {
			if len(m.answers) > 0 {
				m.answers = m.answers[1:]
			}
			L.Push(lua.LNil)
			L.Push(lua.LString("cancelled"))
			return 2
		}
		L.Push(lua.LString(m.answers[0].(string)))
		m.answers = m.answers[1:]
		return 1
	}
	ui := L.NewTable()
	field(ui, "pick", func(L *lua.LState) int {
		o := L.CheckTable(1)
		p := []string{o.RawGetString("title").String()}
		o.RawGetString("items").(*lua.LTable).ForEach(func(_, v lua.LValue) {
			if it, isTable := v.(*lua.LTable); isTable {
				p = append(p, it.RawGetString("title").String())
				if s := it.RawGetString("subtitle"); s != lua.LNil {
					m.rows = append(m.rows, s.String()+" | "+it.RawGetString("detail").String())
				}
			} else {
				p = append(p, v.String())
			}
		})
		m.pickers = append(m.pickers, p)
		return next(L)
	})
	field(ui, "input", func(L *lua.LState) int {
		o := L.CheckTable(1)
		in := o.RawGetString("title").String()
		if v := o.RawGetString("value"); v != lua.LNil {
			in += " = " + v.String()
		}
		m.inputs = append(m.inputs, in)
		return next(L)
	})
	L.SetField(rex, "ui", ui)
	client := L.NewTable()
	field(client, "queue", func(L *lua.LState) int {
		a := L.CheckTable(2)
		m.queued = append(m.queued, L.CheckString(1)+" "+a.RawGetString("session_id").String()+" "+a.RawGetString("window_id").String())
		return 0
	})
	L.SetField(rex, "client", client)
	argv := func(tbl *lua.LTable) []string {
		var out []string
		tbl.ForEach(func(_, v lua.LValue) { out = append(out, v.String()) })
		return out
	}
	notThere := func(L *lua.LState) int {
		L.Push(lua.LNil)
		L.Push(lua.LString("no such file or directory"))
		return 2
	}
	exec := L.NewTable()
	meta := L.NewTable()
	field(meta, "__call", func(L *lua.LState) int {
		if reflect.DeepEqual(argv(L.CheckTable(2)), []string{"/opt/rex-agents", "menus", "print"}) {
			opts := L.CheckTable(3)
			if limit, _ := opts.RawGetString("timeout").(lua.LNumber); limit <= 0 || limit > 2 {
				t.Errorf("menus print ran with timeout %v: a hang would fail the person's config", opts.RawGetString("timeout"))
			}
			m.loadEnv = fromLua(opts.RawGetString("env")).(map[string]any)
			if m.noProgram {
				return notThere(L)
			}
			r := ok(MenuScript())
			if m.printed != nil {
				r = *m.printed
			}
			L.Push(toLua(L, map[string]any{"stdout": r.stdout, "stderr": r.stderr, "code": float64(r.code), "ok": r.code == 0, "timed_out": m.timedOut}))
			return 1
		}
		if m.noExec {
			return notThere(L)
		}
		m.execs = append(m.execs, argv(L.CheckTable(2)))
		env := L.CheckTable(3).RawGetString("env")
		m.envs = append(m.envs, fromLua(env).(map[string]any))
		m.pathSeen = env.(*lua.LTable).RawGetString("PATH").String()
		if len(m.replies) == 0 {
			t.Fatalf("unexpected command %q", m.execs[len(m.execs)-1])
		}
		r := m.replies[0]
		if len(m.replies) > 1 {
			m.replies = m.replies[1:]
		}
		L.Push(toLua(L, map[string]any{"stdout": r.stdout, "stderr": r.stderr, "code": float64(r.code), "ok": r.code == 0}))
		return 1
	})
	L.SetMetatable(exec, meta)
	field(exec, "start", func(L *lua.LState) int {
		if m.noExec {
			return notThere(L)
		}
		if L.CheckTable(2).RawGetString("detach") != lua.LTrue {
			t.Error("the start was not detached, so Rex stops it when the action returns")
		}
		m.starts = append(m.starts, argv(L.CheckTable(1)))
		m.envs = append(m.envs, fromLua(L.CheckTable(2).RawGetString("env")).(map[string]any))
		L.Push(L.NewTable())
		return 1
	})
	L.SetField(rex, "exec", exec)
	jsonT := L.NewTable()
	field(jsonT, "decode", func(L *lua.LState) int {
		var v any
		if err := json.Unmarshal([]byte(L.CheckString(1)), &v); err != nil {
			t.Fatal(err)
		}
		L.Push(toLua(L, v))
		return 1
	})
	L.SetField(rex, "json", jsonT)
	block := L.NewTable()
	field(block, "call", func(L *lua.LState) int {
		L.Push(toLua(L, map[string]any{"foreground": map[string]any{"cwd": "/work/shop"}}))
		return 1
	})
	L.SetField(rex, "block", block)
	field(rex, "call", func(L *lua.LState) int {
		if m.noStatus {
			L.Push(lua.LNil)
			L.Push(lua.LString("unavailable"))
			return 2
		}
		L.Push(toLua(L, map[string]any{"instance_id": "i-front"}))
		return 1
	})
	L.SetGlobal("rex", rex)
	if err := L.DoFile(path); err != nil {
		t.Fatal(err)
	}
	L.SetTop(0)
	if err := L.CallByParam(lua.P{Fn: actions[action], Protect: true}, toLua(L, ctx)); err != nil {
		t.Fatal(err)
	}
}

func (m *menuRun) wantExecs(want ...[]string) {
	m.t.Helper()
	for i := range want {
		want[i] = append([]string{"/opt/rex-agents"}, want[i]...)
	}
	if !reflect.DeepEqual(m.execs, want) && (len(m.execs) > 0 || len(want) > 0) {
		m.t.Errorf("commands\n got %q\nwant %q", m.execs, want)
	}
}

func (m *menuRun) wantPickers(want ...[]string) {
	m.t.Helper()
	if !reflect.DeepEqual(m.pickers, want) {
		m.t.Errorf("pickers\n got %q\nwant %q", m.pickers, want)
	}
}

func agentJSON(pane, label, host string, waiting bool) string {
	b, _ := json.Marshal(map[string]any{
		"pane": pane, "session": "session:" + pane, "label": label, "name": label, "doing": "", "tab_id": "window:" + pane,
		"cwd": "/work/" + label, "state": map[bool]string{true: "blocked", false: "idle"}[waiting], "waiting": waiting,
		"target": pane,
	})
	s := string(b)
	if host != "" {
		s = strings.TrimSuffix(s, "}") + `,"host":"` + host + `","machine":"` + host + `-id","target":"` + pane + `@` + host + `-id"}`
	}
	return s
}

func agentList(unreachable string, agents ...string) execReply {
	return ok(`{"agents":[` + strings.Join(agents, ",") + `],"unreachable":[` + unreachable + `]}`)
}

var listArgs = []string{"list-agents", "--all-hosts", "--json"}

func TestMenuGoListsWaitingFirstThenGoes(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"1"}, replies: []execReply{
		agentList(`{"host":"gone","error":"x"}`, agentJSON("block:a", "api", "", false), agentJSON("block:b", "web", "mac", true)),
		ok(`{}`),
	}}
	m.run("agents_go", nil)
	m.wantPickers([]string{"Go to agent (no answer from gone)", "web", "api"})
	if want := []string{"mac | blocked", "this machine | idle"}; !reflect.DeepEqual(m.rows, want) {
		t.Errorf("rows %q", m.rows)
	}
	m.wantExecs(listArgs, []string{"focus-pane", "--window=block:b@mac-id", "--show", "--front=i-front"})
	if len(m.queued) != 0 {
		t.Errorf("queued %q", m.queued)
	}
	if !strings.HasPrefix(m.pathSeen, "/opt/rex bin:") {
		t.Errorf("PATH %q does not start with rex's folder", m.pathSeen)
	}
}

func TestMenuRowsStartWithTheSessionWhenItHasALabel(t *testing.T) {
	named := strings.Replace(agentJSON("block:a", "shell", "mac", false), `{`, `{"session_label":"billing",`, 1)
	blank := strings.Replace(agentJSON("block:b", "shell", "", false), `{`, `{"session_label":"",`, 1)
	for _, action := range []string{"agents_go", "agents_queue"} {
		m := &menuRun{t: t, replies: []execReply{agentList("", named, blank, agentJSON("block:c", "shell", "", false))}}
		m.run(action, nil)
		want := []string{"billing · mac | idle", "this machine | idle", "this machine | idle"}
		if !reflect.DeepEqual(m.rows, want) {
			t.Errorf("%s: rows %q", action, m.rows)
		}
	}
}

func TestMenuRowsShowTheNameAndWhatTheAgentIsDoing(t *testing.T) {
	doing := strings.Replace(strings.Replace(agentJSON("block:a", "ignored", "mac", true), `"name":"ignored"`, `"name":"rex-agents #2"`, 1), `"doing":""`, `"doing":"Opened PR #31"`, 1)
	plain := strings.Replace(agentJSON("block:b", "ignored", "", true), `"name":"ignored"`, `"name":"Fix the build"`, 1)
	for _, action := range []string{"agents_go", "agents_answer", "agents_queue"} {
		m := &menuRun{t: t, replies: []execReply{agentList("", doing, plain)}}
		m.run(action, nil)
		if want := []string{"Opened PR #31 · mac | blocked", "this machine | blocked"}; !reflect.DeepEqual(m.rows, want) {
			t.Errorf("%s: rows %q", action, m.rows)
		}
		if len(m.pickers) == 0 || !reflect.DeepEqual(m.pickers[0][1:], []string{"rex-agents #2", "Fix the build"}) {
			t.Errorf("%s: titles %q", action, m.pickers)
		}
	}
}

func TestMenuGoQueuesTheTabItIsGivenToSelect(t *testing.T) {
	selects := ok(`{"select":{"session_id":"session:far","window_id":"window:there"}}`)
	for _, tc := range []struct {
		name, action string
		answers      []any
		replies      []execReply
	}{
		{"Go to Agent", "agents_go", []any{"1"}, []execReply{agentList("", agentJSON("block:a", "api", "mac", false)), selects}},
		{"Go to this agent", "agents_answer", []any{"go"}, []execReply{agentList("", agentJSON("block:a", "api", "mac", true)), ok(`{"waiting":true,"lines":["Continue?"]}`), selects}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &menuRun{t: t, answers: tc.answers, replies: tc.replies}
			m.run(tc.action, map[string]any{"server": "mac"})
			last := m.execs[len(m.execs)-1]
			if got := last[len(last)-1]; got != "--front=i-front" {
				t.Errorf("ran %q", last)
			}
			if want := []string{"session.select session:far window:there"}; !reflect.DeepEqual(m.queued, want) {
				t.Errorf("queued %q", m.queued)
			}
		})
	}
}

func TestMenuGoShowsWhyItCouldNotGo(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"1"}, replies: []execReply{
		agentList("", agentJSON("block:a", "api", "", false)), fails("rex-agents: no such pane\n"),
	}}
	m.run("agents_go", nil)
	m.wantPickers([]string{"Go to agent", "api"}, []string{"Go to api", "rex-agents: no such pane"})
}

const promptOne = `{"waiting":true,"state":"blocked","lines":["ignored"],"prompt":{"id":"one","question":["Bash command"," touch a","Proceed?"],"options":[{"n":1,"label":"Yes"},{"n":2,"label":"No"}]}}`
const promptTwo = `{"waiting":true,"state":"blocked","prompt":{"id":"two","question":["touch b"],"options":[{"n":1,"label":"Yes"},{"n":2,"label":"No"}]}}`

func TestMenuAnswerShowsTheQuestionFirstAndPressesTheChosenOption(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"option2"}, replies: []execReply{
		agentList("", agentJSON("block:a", "api", "", false), agentJSON("block:b", "web", "", true)),
		ok(promptOne), ok("pressed"),
	}}
	m.run("agents_answer", nil)
	m.wantPickers([]string{"Answer web", "Bash command", " touch a", "Proceed?", "1. Yes", "2. No", "Go to this agent"})
	m.wantExecs(listArgs,
		[]string{"peek-prompt", "--json", "--window=block:b"},
		[]string{"respond", "2", "--prompt=one", "--window=block:b"})
}

func TestMenuAnswerOnAnotherMachineUsesItsRexAlone(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"option1"}, replies: []execReply{
		agentList("", agentJSON("block:b", "web", "mac", true)), ok(promptOne), ok("pressed"),
	}}
	m.run("agents_answer", nil)
	m.wantExecs(listArgs,
		[]string{"peek-prompt", "--json", "--window=block:b@mac-id", "--rex-only"},
		[]string{"respond", "1", "--prompt=one", "--window=block:b@mac-id", "--rex-only"})
}

func TestMenuAnswerQuestionRowPressesNothing(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"line1"}, replies: []execReply{
		agentList("", agentJSON("block:b", "web", "", true)), ok(promptOne),
	}}
	m.run("agents_answer", nil)
	if len(m.pickers) != 2 {
		t.Fatalf("%d pickers, want the same one twice", len(m.pickers))
	}
	peek := []string{"peek-prompt", "--json", "--window=block:b"}
	m.wantExecs(listArgs, peek, peek)
}

func TestMenuAnswerFirstRowIsNotAnOptionWithoutAQuestion(t *testing.T) {
	m := &menuRun{t: t, replies: []execReply{
		agentList("", agentJSON("block:b", "web", "", true)),
		ok(`{"waiting":true,"state":"blocked","prompt":{"id":"one","question":[],"options":[{"n":1,"label":"Yes"},{"n":2,"label":"No"}]}}`),
	}}
	m.run("agents_answer", nil)
	m.wantPickers([]string{"Answer web", "Choose an answer", "1. Yes", "2. No", "Go to this agent"})
}

func TestMenuAnswerWithNoPromptShowsTheLines(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"go"}, replies: []execReply{
		agentList("", agentJSON("block:b", "web", "", true)),
		ok(`{"waiting":true,"state":"blocked","lines":["Do you trust this folder?"]}`),
		ok(`{}`),
	}}
	m.run("agents_answer", nil)
	m.wantPickers([]string{"Answer web", "Do you trust this folder?", "Go to this agent"})
	m.wantExecs(listArgs,
		[]string{"peek-prompt", "--json", "--window=block:b"},
		[]string{"focus-pane", "--window=block:b", "--show", "--front=i-front"})
}

func TestMenuAnswerRefusalShowsTheReasonThenTheNewQuestion(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"option1", "ok", nil}, replies: []execReply{
		agentList("", agentJSON("block:b", "web", "", true)),
		ok(promptOne), fails("rex-agents: nothing was pressed: the prompt changed\n"), ok(promptTwo),
	}}
	m.run("agents_answer", nil)
	m.wantPickers(
		[]string{"Answer web", "Bash command", " touch a", "Proceed?", "1. Yes", "2. No", "Go to this agent"},
		[]string{"Answer web", "rex-agents: nothing was pressed: the prompt changed"},
		[]string{"Answer web", "touch b", "1. Yes", "2. No", "Go to this agent"},
	)
	peek := []string{"peek-prompt", "--json", "--window=block:b"}
	m.wantExecs(listArgs, peek, []string{"respond", "1", "--prompt=one", "--window=block:b"}, peek)
}

func TestMenuAnswerWithNobodyWaiting(t *testing.T) {
	m := &menuRun{t: t, replies: []execReply{agentList("", agentJSON("block:a", "api", "", false))}}
	m.run("agents_answer", nil)
	m.wantPickers([]string{"Answer a prompt", "No agent is waiting"})
}

func TestMenuAnswerWithSeveralWaitingPicksFirst(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"2"}, replies: []execReply{
		agentList("", agentJSON("block:a", "api", "", true), agentJSON("block:b", "web", "", true)), ok(promptOne),
	}}
	m.run("agents_answer", nil)
	m.wantExecs(listArgs, []string{"peek-prompt", "--json", "--window=block:b"})
}

func TestMenuQueuePassesTypedTextAfterTheDash(t *testing.T) {
	for _, text := range []string{"--help me", "ls"} {
		m := &menuRun{t: t, answers: []any{"1", text}, replies: []execReply{
			agentList("", agentJSON("block:b", "web", "mac", false)), ok("queued q-1"),
		}}
		m.run("agents_queue", nil)
		m.wantExecs(listArgs, []string{"queue", "--window=block:b@mac-id", "--", text})
	}
}

func workingJSON(pane, label, host string) string {
	return strings.Replace(agentJSON(pane, label, host, false), `"state":"idle"`, `"state":"working","working":true`, 1)
}

func TestMenuInterruptListsWorkingAgentsAndStopsThePickedOne(t *testing.T) {
	list := agentList("", agentJSON("block:a", "api", "", false), workingJSON("block:b", "web", "mac"), agentJSON("block:c", "ask", "", true))
	m := &menuRun{t: t, answers: []any{"1"}, replies: []execReply{list, ok("interrupted")}}
	m.run("agents_interrupt", nil)
	if m.pickers[0][0] != "Interrupt an agent" || !reflect.DeepEqual(m.pickers[0][1:], []string{"web"}) {
		t.Errorf("pickers %q", m.pickers)
	}
	if len(m.inputs) != 0 {
		t.Errorf("asked for text: %q", m.inputs)
	}
	m.wantExecs(listArgs, []string{"interrupt", "--window=block:b@mac-id"})
}

func TestMenuInterruptWithNobodyWorking(t *testing.T) {
	m := &menuRun{t: t, replies: []execReply{agentList("", agentJSON("block:a", "api", "", false))}}
	m.run("agents_interrupt", nil)
	m.wantPickers([]string{"Interrupt an agent", "No agent is working"})
}

var startCtx = map[string]any{"session_id": "session:s", "block_id": "block:p"}

func TestMenusSayWhenTheProgramIsNotThere(t *testing.T) {
	for _, action := range []string{"agents_go", "agents_answer", "agents_queue", "agents_interrupt"} {
		m := &menuRun{t: t, noExec: true}
		m.run(action, startCtx)
		if len(m.pickers) != 1 || m.pickers[0][1] != "Could not run /opt/rex-agents (no such file or directory). Run rex-agents menus install again." {
			t.Errorf("%s: %q", action, m.pickers)
		}
	}
}

func TestMenuCommandsCarryTheSavedEnvironment(t *testing.T) {
	saved := map[string]string{"REX_AGENTS_HOST_NAME": `my "desk" \ one`, "XDG_STATE_HOME": "/state\nhome"}
	waiting := agentList("", agentJSON("block:b", "web", "mac", true))
	for _, tc := range []struct {
		action   string
		answers  []any
		replies  []execReply
		commands int
	}{
		{"agents_go", []any{"1"}, []execReply{waiting, ok(`{}`)}, 2},
		{"agents_answer", []any{"option1"}, []execReply{waiting, ok(promptOne), ok("pressed")}, 3},
		{"agents_queue", []any{"1", "go on"}, []execReply{waiting, ok("queued q-1")}, 2},
		{"agents_interrupt", []any{"1"}, []execReply{agentList("", workingJSON("block:b", "web", "mac")), ok("interrupted")}, 2},
	} {
		t.Run(tc.action, func(t *testing.T) {
			m := &menuRun{t: t, saved: saved, answers: tc.answers, replies: tc.replies}
			m.run(tc.action, startCtx)
			for k, v := range saved {
				if m.loadEnv[k] != v {
					t.Errorf("menus print: %s = %q, want %q", k, m.loadEnv[k], v)
				}
			}
			if len(m.envs) != tc.commands {
				t.Fatalf("%d commands, want %d: %q, started %q", len(m.envs), tc.commands, m.execs, m.starts)
			}
			for i, env := range m.envs {
				for k, v := range saved {
					if env[k] != v {
						t.Errorf("command %d: %s = %q, want %q", i, k, env[k], v)
					}
				}
			}
		})
	}
}

func TestMenusThatCannotLoadSayWhy(t *testing.T) {
	const look = " Run it in a terminal to see why, then run rex config reload."
	for _, tc := range []struct {
		name string
		run  menuRun
		want string
	}{
		{"the program is missing", menuRun{noProgram: true},
			"Could not run /opt/rex-agents (no such file or directory). Run rex-agents menus install again, then rex config reload."},
		{"it fails", menuRun{printed: &execReply{stderr: "unknown command\n\"print\"", code: 1}},
			"/opt/rex-agents menus print failed: unknown command \"print\"" + look},
		{"it fails silently", menuRun{printed: &execReply{code: 3}},
			"/opt/rex-agents menus print failed: it exited 3" + look},
		{"it is too slow", menuRun{printed: &execReply{code: -1}, timedOut: true},
			"/opt/rex-agents menus print did not answer within 1 s." + look},
		{"it prints text that is not Lua", menuRun{printed: &execReply{stdout: "Usage: rex-agents [command]"}},
			"/opt/rex-agents menus print printed no menus: menus line:1"},
		{"it prints nothing", menuRun{printed: &execReply{}},
			"/opt/rex-agents menus print printed no menus: no actions in its output." + look},
		{"it prints Lua with no actions in it", menuRun{printed: &execReply{stdout: "return {}"}},
			"/opt/rex-agents menus print printed no menus: no actions in its output." + look},
		{"what it prints raises", menuRun{printed: &execReply{stdout: "error('boom')"}},
			"/opt/rex-agents menus print printed no menus: menus:1: boom." + look},
	} {
		for _, action := range []struct{ name, title string }{
			{"agents_go", "Go to agent"}, {"agents_answer", "Answer a prompt"}, {"agents_queue", "Queue a prompt"}, {"agents_interrupt", "Interrupt an agent"},
		} {
			t.Run(tc.name+"/"+action.name, func(t *testing.T) {
				m := tc.run
				m.t = t
				m.run(action.name, startCtx)
				if len(m.pickers) != 1 || len(m.pickers[0]) != 2 || m.pickers[0][0] != action.title ||
					!strings.HasPrefix(m.pickers[0][1], tc.want) || !strings.HasSuffix(m.pickers[0][1], "rex config reload.") {
					t.Errorf("got  %q\nwant %q", m.pickers, tc.want)
				}
				if len(m.execs)+len(m.starts) != 0 {
					t.Errorf("ran %q, started %q", m.execs, m.starts)
				}
			})
		}
	}
}

func TestMenuGoOfAFrontServerThatCannotBeReadMatchesNone(t *testing.T) {
	m := &menuRun{t: t, answers: []any{"1"}, noStatus: true, replies: []execReply{agentList("", agentJSON("block:a", "api", "", false)), ok(`{}`)}}
	m.run("agents_go", nil)
	m.wantExecs(listArgs, []string{"focus-pane", "--window=block:a", "--show", "--front=unknown"})
}
