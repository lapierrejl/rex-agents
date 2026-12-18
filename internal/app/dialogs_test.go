package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/lock"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var pane = backend.PaneRef{Host: "local", Session: "s", Pane: "block:p"}

// trustPane is a fake pane on Claude's trust dialog. clearAfter keys clear
// it (0 never does). meet, if set, makes the first four screen reads wait for
// each other for a moment, so two answerers that are not serialised both see
// the dialog before either presses.
type trustPane struct {
	*fake.Fake
	t          *testing.T
	clearAfter int

	mu      sync.Mutex
	pressed int
	reads   int
	meet    chan struct{}
}

func newTrustPane(t *testing.T, clearAfter int) *trustPane {
	f := fake.New()
	f.AddPane(pane, "worker", 1)
	tp := &trustPane{Fake: f, t: t, clearAfter: clearAfter}
	s, rec := dialog(t, "claude_trust")
	f.SetStatus(pane, rec)
	f.SetScreen(pane, s)
	return tp
}

func (p *trustPane) Capture(ctx context.Context, ref backend.PaneRef) (backend.Screen, error) {
	p.mu.Lock()
	p.reads++
	meet := p.meet
	first := p.reads <= 4
	p.mu.Unlock()
	if meet != nil && first {
		select {
		case meet <- struct{}{}:
		case <-meet:
		case <-time.After(150 * time.Millisecond):
		}
	}
	return p.Fake.Capture(ctx, ref)
}

func (p *trustPane) SendKey(ctx context.Context, ref backend.PaneRef, keys ...string) error {
	if err := p.Fake.SendKey(ctx, ref, keys...); err != nil {
		return err
	}
	p.mu.Lock()
	p.pressed++
	clear := p.clearAfter > 0 && p.pressed >= p.clearAfter
	p.mu.Unlock()
	if clear {
		s := screenFixture(p.t, "../backend/rex/testdata/claude_ready.vt")
		p.SetStatus(ref, &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 1})
		p.SetScreen(ref, s)
	}
	return nil
}

func (p *trustPane) keys() int { return len(p.SentKeys()) }

func dialogsFor(t *testing.T, be backend.Backend) *Dialogs {
	t.Helper()
	cfg := config.Defaults()
	c := cfg.Agents["claude"]
	c.Dialogs.Trust = config.TrustAccept
	cfg.Agents["claude"] = c
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	l := lock.Files{Dir: t.TempDir(), Poll: time.Millisecond}
	return &Dialogs{Backend: be, Adapters: reg, Clock: clock.Real{}, Marks: memory.NewMarks(), Poll: time.Millisecond, Timeout: 40 * time.Millisecond, Lock: l.Lock}
}

func claude(t *testing.T, d *Dialogs) *agent.Adapter {
	a, _ := d.Adapters.ByName("claude")
	return a
}

func TestTwoAnswerersNeverBothPressForOneDialog(t *testing.T) {
	be := newTrustPane(t, 2)
	be.meet = make(chan struct{})
	d := dialogsFor(t, be)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := d.AcceptTrust(context.Background(), claude(t, d), pane); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := be.keys(); got != 2 {
		t.Fatalf("%d keys pressed for one dialog: the pane lock must serialise answerers", got)
	}
}

func TestADialogThatSurvivesItsKeysIsNeverKeyedAgain(t *testing.T) {
	be := newTrustPane(t, 0)
	d := dialogsFor(t, be)
	acc, err := d.AcceptTrust(context.Background(), claude(t, d), pane)
	if !acc || !errors.Is(err, ErrTrustStays) {
		t.Fatalf("accepted %v, err %v", acc, err)
	}
	if be.keys() != 2 {
		t.Fatalf("%d keys", be.keys())
	}
	for range 3 {
		if acc, err := d.AcceptTrust(context.Background(), claude(t, d), pane); acc || err != nil {
			t.Fatalf("pressed again: %v %v", acc, err)
		}
	}
	if be.keys() != 2 {
		t.Fatalf("%d keys after retries: the same dialog must never be keyed twice", be.keys())
	}
}

func TestOnPaneAnswersOnlyPanesRexAgentsStarted(t *testing.T) {
	be := newTrustPane(t, 2)
	d := dialogsFor(t, be)
	if acc, err := d.OnPane(context.Background(), pane); acc || err != nil || be.keys() != 0 {
		t.Fatalf("a pane rex-agents did not start got keys: %v %v %d", acc, err, be.keys())
	}
	if err := d.Register(context.Background(), pane); err != nil {
		t.Fatal(err)
	}
	if acc, err := d.OnPane(context.Background(), pane); !acc || err != nil || be.keys() != 2 {
		t.Fatalf("a started pane: %v %v %d", acc, err, be.keys())
	}
}

func TestRegisterClearsTheTurnMarksOfAnEarlierAgent(t *testing.T) {
	d := dialogsFor(t, newTrustPane(t, 0))
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if err := d.Marks.Update(context.Background(), pane, func(core.Marks) (core.Marks, error) {
		return core.Marks{TurnEndedAt: at, TurnStartedAt: at.Add(-time.Second)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.Register(context.Background(), pane); err != nil {
		t.Fatal(err)
	}
	m, _ := d.Marks.Get(context.Background(), pane)
	if !m.TurnEndedAt.IsZero() || !m.TurnStartedAt.IsZero() || m.StartedAt.IsZero() {
		t.Fatalf("marks after Register: %+v", m)
	}
}

// unlocked is Dialogs for a test that answers no dialog: its lock is always free.
func unlocked() *Dialogs {
	return &Dialogs{Lock: func(context.Context, string) (func(), error) { return func() {}, nil }}
}
