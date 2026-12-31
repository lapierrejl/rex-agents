package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var errBadQueue = errors.New("queue.json: broken")

// partQueue is a queue that cannot read the pane bad.
type partQueue struct {
	*memory.Queue
	bad backend.PaneKey
}

func (q partQueue) List(ctx context.Context, p backend.PaneRef) ([]core.Entry, error) {
	if p.Key() == q.bad {
		return nil, errBadQueue
	}
	return q.Queue.List(ctx, p)
}

func (q partQueue) ListAll(ctx context.Context) ([]store.PaneEntry, error) {
	all, _ := q.Queue.ListAll(ctx)
	var readable []store.PaneEntry
	for _, pe := range all {
		if pe.Pane.Key() != q.bad {
			readable = append(readable, pe)
		}
	}
	return readable, store.ErrUnreadablePane
}

func TestQueueRowsAtOnePaneReadOnlyThatPane(t *testing.T) {
	ctx := context.Background()
	be := fake.New()
	bad := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:a"}
	good := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:b"}
	be.AddPane(bad, "a", 1)
	be.AddPane(good, "b", 2)
	rules := config.Defaults().Rules()
	q := app.Queuer{Rules: rules, Backend: be, Queue: partQueue{memory.NewQueue(rules), bad.Key()}, Clock: clock.NewFake(time.Unix(0, 0)),
		Names: func(context.Context, []string) map[string]string { return nil }}
	for _, p := range []backend.PaneRef{bad, good} {
		if _, err := q.Add(ctx, p, app.Caller{}, "x"); err != nil {
			t.Fatal(err)
		}
	}
	loc := app.Locator{Local: be}
	if rows, err := q.RowsAt(ctx, loc, app.Located{Route: app.PaneHere, Query: "a"}); !errors.Is(err, errBadQueue) || len(rows) != 0 {
		t.Fatalf("unreadable pane: %+v %v", rows, err)
	}
	if rows, err := q.RowsAt(ctx, loc, app.Located{Route: app.PaneHere, Query: "b"}); err != nil || len(rows) != 1 || rows[0].Label != "b" {
		t.Fatalf("readable pane: %+v %v", rows, err)
	}
}
