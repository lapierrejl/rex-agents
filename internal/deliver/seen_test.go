package deliver

import (
	"context"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// A pane is Host+Pane; the session on a PaneRef must not split its history.
func TestSeenHistoryIsKeyedByHostAndPaneNotSession(t *testing.T) {
	be := fake.New()
	a := backend.PaneRef{Host: "local", Session: "s1", Pane: "p"}
	b := backend.PaneRef{Host: "local", Session: "s2", Pane: "p"}
	other := backend.PaneRef{Host: "other", Session: "s1", Pane: "p"}
	for _, ref := range []backend.PaneRef{a, b, other} {
		be.AddPane(ref, "w", 1)
	}
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	be.SetStatus(a, &backend.StatusRecord{State: "idle", UpdatedAt: t0})
	be.SetStatus(b, &backend.StatusRecord{State: "idle", UpdatedAt: t0.Add(time.Minute)})
	be.SetStatus(other, &backend.StatusRecord{State: "idle", UpdatedAt: t0.Add(2 * time.Minute)})
	d := &Deliverer{Backend: be, Marks: memory.NewMarks()}
	ctx := context.Background()

	first, _ := d.snapshot(ctx, a)
	again, _ := d.snapshot(ctx, b)
	if !first.Since.Equal(t0) || !again.Since.Equal(t0) {
		t.Fatalf("the same host and pane keeps one history: %v then %v", first.Since, again.Since)
	}
	if o, _ := d.snapshot(ctx, other); !o.Since.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("another host is another pane: %v", o.Since)
	}
	if len(d.seen) != 2 {
		t.Fatalf("%d panes tracked", len(d.seen))
	}
}

// An event handled after the pane closed must not bring its history back.
func TestAnEventAfterTheCloseKeepsNoHistory(t *testing.T) {
	be := fake.New()
	p := backend.PaneRef{Host: "local", Session: "s", Pane: "p"}
	be.AddPane(p, "w", 1)
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	be.SetStatus(p, &backend.StatusRecord{State: "done", UpdatedAt: t0})
	rules := config.Defaults().Rules()
	d := &Deliverer{Backend: be, Mail: memory.NewMail(), Queue: memory.NewQueue(rules), Marks: memory.NewMarks(), Clock: clock.NewFake(t0)}
	ctx := context.Background()
	if _, err := d.snapshot(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := d.PaneClosed(ctx, p); err != nil {
		t.Fatal(err)
	}
	d.Observe(p, &backend.StatusRecord{State: "working", UpdatedAt: t0.Add(time.Second)})
	if len(d.seen) != 0 {
		t.Fatalf("%d panes tracked after the close", len(d.seen))
	}
}

// An event from before a newer read, handled after it, must not take back the
// change the read showed.
func TestALateOldEventLeavesTheNewerChange(t *testing.T) {
	be := fake.New()
	p := backend.PaneRef{Host: "local", Session: "s", Pane: "p"}
	be.AddPane(p, "w", 1)
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	d := &Deliverer{Backend: be, Marks: memory.NewMarks(), Clock: clock.NewFake(t0)}
	ctx := context.Background()
	be.SetStatus(p, &backend.StatusRecord{State: "done", UpdatedAt: t0})
	if _, err := d.snapshot(ctx, p); err != nil {
		t.Fatal(err)
	}
	be.SetStatus(p, &backend.StatusRecord{State: "working", UpdatedAt: t0.Add(2 * time.Second)})
	if _, err := d.snapshot(ctx, p); err != nil {
		t.Fatal(err)
	}
	d.Observe(p, &backend.StatusRecord{State: "done", UpdatedAt: t0.Add(time.Second)})
	s, err := d.snapshot(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if want := t0.Add(2 * time.Second); !s.ChangedAt.Equal(want) {
		t.Fatalf("ChangedAt %v, want %v", s.ChangedAt, want)
	}
}

// A read that started before the events it is handled after must not take
// back the newer change they showed.
func TestALateOldReadLeavesTheNewerChange(t *testing.T) {
	be := fake.New()
	p := backend.PaneRef{Host: "local", Session: "s", Pane: "p"}
	be.AddPane(p, "w", 1)
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	d := &Deliverer{Backend: be, Marks: memory.NewMarks(), Clock: clock.NewFake(t0)}
	ctx := context.Background()
	be.SetStatus(p, &backend.StatusRecord{State: "done", UpdatedAt: t0})
	if _, err := d.snapshot(ctx, p); err != nil {
		t.Fatal(err)
	}
	d.Observe(p, &backend.StatusRecord{State: "working", UpdatedAt: t0.Add(time.Second)})
	d.Observe(p, &backend.StatusRecord{State: "done", UpdatedAt: t0.Add(2 * time.Second)})
	be.SetStatus(p, &backend.StatusRecord{State: "working", UpdatedAt: t0.Add(time.Second)})
	s, err := d.snapshot(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if want := t0.Add(2 * time.Second); !s.ChangedAt.Equal(want) {
		t.Fatalf("ChangedAt %v, want %v", s.ChangedAt, want)
	}
}
