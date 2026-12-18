package wire_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/version"
	"github.com/lapierrejl/rex-agents/internal/wire"
)

var (
	bg   = context.Background()
	pane = backend.PaneRef{Host: "local", Session: "s", Pane: "block:p1"}
	orch = backend.PaneRef{Host: "local", Session: "s", Pane: "block:orch"}
)

type env struct {
	t   *testing.T
	dir string
	cfg config.Config
	reg *agent.Registry
	clk *clock.Fake
	be  *fake.Fake
}

func newEnv(t *testing.T) *env {
	cfg := config.Defaults()
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../backend/rex/testdata/claude_ready.vt")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: t.TempDir(), cfg: cfg, reg: reg, clk: clock.NewFake(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)), be: fake.New()}
	e.be.AddPane(pane, "worker", 100)
	e.be.SetScreen(pane, rex.ParseVT(string(b)))
	e.be.SetStatus(pane, &backend.StatusRecord{App: "claude-code", State: "idle", UpdatedAt: e.clk.Now().Add(-time.Minute), OwnerPID: 100})
	return e
}

func (e *env) build() (*wire.Graph, error) {
	st, err := wire.OpenStore(e.cfg, e.dir, e.clk, e.t.Logf)
	if err != nil {
		return nil, err
	}
	machines := remote.Directory{Config: e.cfg, Hosts: &remote.Fake{}, Routes: &remote.MemoryRoutes{}}
	return wire.Build(e.cfg, e.dir, st, e.be, &remote.Fake{}, machines, e.reg, e.clk, e.t.Logf), nil
}

// run builds the graph over the shared state dir and runs its watcher, as a
// service start would.
func (e *env) run() (g *wire.Graph, stop func()) {
	g, err := e.build()
	if err != nil {
		e.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { defer close(done); _ = g.Watcher.Run(ctx) }()
	return g, func() {
		cancel()
		// A stopping watcher waits for a submit in flight, which waits on the
		// fake clock: move it until the grace runs out.
		for finished := false; !finished; {
			select {
			case <-done:
				finished = true
			case <-time.After(5 * time.Millisecond):
				e.clk.Advance(e.cfg.Timing.ShutdownGrace.Std())
			}
		}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// advanceBy moves the fake clock by d once a timer is due at that moment. The
// watcher registers its timers after the effect a test waits on (text typed,
// mail sent), so an Advance straight after that effect can pass them by.
func (e *env) advanceBy(what string, d time.Duration) {
	e.t.Helper()
	at := e.clk.Now().Add(d)
	eventually(e.t, "a timer for "+what, func() bool { return e.clk.HasTimerAt(at) })
	e.clk.Advance(d)
}

func (e *env) typed() []string {
	var out []string
	for _, s := range e.be.SentText() {
		out = append(out, s.Text)
	}
	return out
}

func (e *env) audit() string {
	b, _ := os.ReadFile(filepath.Join(e.dir, "audit.jsonl"))
	return string(b)
}

func TestFileStoresDriveTheWatcherAndTheAuditLog(t *testing.T) {
	e := newEnv(t)
	g, stop := e.run()
	defer stop()

	if _, err := g.Store.Queue().Add(bg, pane, core.Entry{Text: "do it", QueuedAt: e.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "queued text typed", func() bool { return len(e.typed()) == 1 })
	e.advanceBy("the submit delay", e.cfg.Timing.SubmitDelay.Std())
	eventually(t, "submitted", func() bool { return strings.Contains(e.audit(), `"verdict":"submitted"`) })
	line := e.audit()
	for _, want := range []string{`"action":"type"`, `"state_before":"idle"`, `"entry_id":"q1"`} {
		if !strings.Contains(line, want) {
			t.Errorf("audit %q lacks %s", line, want)
		}
	}
	if keys := e.be.SentKeys(); len(keys) != 1 || keys[0].Key != backend.KeyEnter {
		t.Fatalf("%v", keys)
	}

	// The pane takes it.
	e.be.SetStatus(pane, &backend.StatusRecord{App: "claude-code", State: "working", UpdatedAt: e.clk.Now(), OwnerPID: 100})
	e.be.Emit(backend.Event{Kind: backend.StatusChanged, Pane: pane})
	eventually(t, "entry removed", func() bool { es, _ := g.Store.Queue().List(bg, pane); return len(es) == 0 })
	eventually(t, "taken audited", func() bool { return strings.Contains(e.audit(), `"action":"taken"`) })
	lines := strings.Split(strings.TrimSpace(e.audit()), "\n")
	for _, want := range []string{`"action":"taken"`, `"entry_id":"q1"`, `"state_before":"working"`} {
		if last := lines[len(lines)-1]; !strings.Contains(last, want) {
			t.Errorf("audit %q lacks %s", last, want)
		}
	}
}

func TestMailWakeIsAudited(t *testing.T) {
	e := newEnv(t)
	g, stop := e.run()
	defer stop()
	if _, err := g.Store.Mail().Send(bg, pane, store.Message{From: store.Sender{Pane: orch, Label: "orch"}, Subject: "s", Body: "b", SentAt: e.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	e.advanceBy("the mail grace", e.cfg.Timing.MailGrace.Std())
	eventually(t, "wake typed", func() bool { return len(e.typed()) == 1 })
	if got := e.typed()[0]; !strings.HasPrefix(got, "You have 1 unread message from orch.") || strings.Contains(got, "b\n") {
		t.Fatalf("%q", got)
	}
	e.advanceBy("the submit delay", e.cfg.Timing.SubmitDelay.Std())
	eventually(t, "audited", func() bool { return strings.Contains(e.audit(), `"action":"wake"`) })
}

// A crash leaves the entry delivering on disk; the next start must stall it
// at once (no clock moving), and never type it again.
func TestAnEntryLeftDeliveringByACrashIsStalledAndNeverRetyped(t *testing.T) {
	e := newEnv(t)
	g0, err := e.build()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := g0.Store.Queue().Add(bg, pane, core.Entry{Text: "half typed", QueuedAt: e.clk.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := g0.Store.Queue().Update(bg, entry.MarkTyped(e.clk.Now())); err != nil {
		t.Fatal(err)
	}

	g, stop := e.run()
	defer stop()
	eventually(t, "stalled by recovery", func() bool {
		es, _ := g.Store.Queue().List(bg, pane)
		return len(es) == 1 && es[0].State == core.EntryStalled
	})
	e.clk.Advance(time.Minute)
	time.Sleep(100 * time.Millisecond)
	if got := e.typed(); len(got) != 0 {
		t.Fatalf("typed after the crash: %q", got)
	}
}

func TestASecondWatchOnTheSameStateDirFailsWithAClearError(t *testing.T) {
	e := newEnv(t)
	_, stop := e.run()
	defer stop()
	time.Sleep(100 * time.Millisecond)
	g2, err := e.build()
	if err != nil {
		t.Fatal(err)
	}
	err = g2.Watcher.Run(bg)
	if err == nil || !strings.Contains(err.Error(), "already running") || !strings.Contains(err.Error(), e.dir) {
		t.Fatalf("second Run = %v", err)
	}
}

// Several typers over one state dir, with no watcher lock between them: the
// store's claim keeps it to one typing.
func TestTypersOverOneFileStoreTypeAnEntryOnce(t *testing.T) {
	e := newEnv(t)
	var graphs []*wire.Graph
	for i := 0; i < 4; i++ {
		g, err := e.build()
		if err != nil {
			t.Fatal(err)
		}
		graphs = append(graphs, g)
	}
	if _, err := graphs[0].Store.Queue().Add(bg, pane, core.Entry{Text: "once", QueuedAt: e.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, g := range graphs {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = g.Deliverer.Advance(bg, pane) }()
	}
	eventually(t, "typed", func() bool { return len(e.typed()) >= 1 })
	e.advanceBy("the submit delay", e.cfg.Timing.SubmitDelay.Std())
	wg.Wait()
	if got := e.typed(); len(got) != 1 {
		t.Fatalf("typed %q", got)
	}
}

// A pane closed with unread mail used to be closed again and again: each close
// rewrote mail.json, which woke the watcher, which found the pane gone.
func TestAClosedPaneWithUnreadMailIsClosedOnceAndPruned(t *testing.T) {
	e := newEnv(t)
	e.be.SetStatus(pane, &backend.StatusRecord{App: "claude-code", State: "working", UpdatedAt: e.clk.Now(), OwnerPID: 100})
	g, stop := e.run()
	if _, err := g.Store.Mail().Send(bg, pane, store.Message{From: store.Sender{Pane: orch, Label: "orch"}, Subject: "s", Body: "b", SentAt: e.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	_ = e.be.ClosePane(bg, pane)
	e.be.Emit(backend.Event{Kind: backend.PaneClosed, Pane: pane})
	eventually(t, "mailbox closed", func() bool {
		_, err := g.Store.Mail().Send(bg, pane, store.Message{Body: "late"})
		return err != nil
	})

	files := func() string {
		var b strings.Builder
		_ = filepath.WalkDir(filepath.Join(e.dir, "panes"), func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && !strings.HasSuffix(path, ".lock") {
				data, _ := os.ReadFile(path)
				info, _ := d.Info()
				fmt.Fprintf(&b, "%s %d %s\n", path, info.ModTime().UnixNano(), data)
			}
			return nil
		})
		return b.String()
	}
	// Whatever the watcher still writes to close the mailbox is not the bug;
	// a snapshot is taken once two looks, a beat apart, agree.
	before := files()
	eventually(t, "the store to settle after the close", func() bool {
		time.Sleep(100 * time.Millisecond)
		now := files()
		settled := now == before
		before = now
		return settled
	})
	for i := 0; i < 4; i++ {
		e.clk.Advance(e.cfg.Timing.StoreRescan.Std())
		time.Sleep(60 * time.Millisecond)
	}
	if after := files(); after != before {
		t.Fatalf("the store was written again:\nbefore %s\nafter %s", before, after)
	}

	// A restart finds the closed mailbox and leaves it alone too.
	stop()
	_, stop = e.run()
	defer stop()
	time.Sleep(150 * time.Millisecond)
	if after := files(); after != before {
		t.Fatalf("a restart wrote to it:\nbefore %s\nafter %s", before, after)
	}

	eventually(t, "pruned once it has been quiet for mail_keep_closed", func() bool {
		e.clk.Advance(e.cfg.Timing.Prune.Std())
		_, err := os.Stat(filepath.Join(e.dir, "panes", "local"))
		entries, _ := os.ReadDir(filepath.Join(e.dir, "panes", "local"))
		return err != nil || len(entries) == 0
	})
}

func TestTheWatcherRecordsItsVersionPidConfigAndHostName(t *testing.T) {
	e := newEnv(t)
	e.cfg.File, e.cfg.Host.Name = "/cfg/config.toml", "here"
	g, stop := e.run()
	defer stop()
	var got store.WatcherInfo
	eventually(t, "the watcher records itself", func() bool {
		var err error
		got, err = g.Store.WatcherInfo().Get(bg)
		return err == nil
	})
	want := store.WatcherInfo{Version: version.String(), PID: os.Getpid(), ConfigFile: "/cfg/config.toml", HostName: "here"}
	if got != want {
		t.Fatalf("watcher info = %+v, want %+v", got, want)
	}
}

func TestMailToAnOlderMachineIsSentAgainWithoutTheIDAndKeepsItsMessageID(t *testing.T) {
	e := newEnv(t)
	e.cfg.Host.Name = "me"
	e.cfg.Hosts = map[string]config.Host{"b": {Server: "b.example"}}
	older := &remote.Fake{IDs: map[string]backend.ServerID{"": {Host: "h-me", Instance: "i0"}}}
	older.Answer = func(c remote.Call) (remote.Reply, error) {
		if c.From.ID != "" {
			return remote.Reply{Exit: remote.ExitFailed, Stderr: "rex-agents: receive: unknown flag: --from-id\n"}, nil
		}
		return remote.Reply{Stdout: "sent #1 to block:w\n"}, nil
	}
	st, err := wire.OpenStore(e.cfg, e.dir, e.clk, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	machines, peer := wire.Machines(e.cfg, st, older, older, t.Logf)
	g := wire.Build(e.cfg, e.dir, st, e.be, peer, machines, e.reg, e.clk, t.Logf)
	b, _, err := machines.HostNamed(bg, "b")
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Outbox.Send(bg, b, store.HeldMail{Target: "worker", From: remote.Origin{Host: "me", Pane: "block:orch", Label: "orch"}, Subject: "s", Body: "hi"})
	if err != nil || out.Held || out.Reply.Exit != 0 {
		t.Fatalf("%+v %v", out, err)
	}
	calls := older.Calls()
	if len(calls) != 2 || calls[0].From.ID != "h-me" || calls[1].From.ID != "" || calls[0].From.MessageID == "" || calls[1].From.MessageID != calls[0].From.MessageID {
		t.Fatalf("%+v", calls)
	}
}
