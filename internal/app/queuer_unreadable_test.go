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
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// partQueue is a queue with a pane it cannot read.
type partQueue struct{ *memory.Queue }

func (q partQueue) ListAll(ctx context.Context) ([]store.PaneEntry, error) {
	all, _ := q.Queue.ListAll(ctx)
	return all, store.ErrUnreadablePane
}

func TestQueueRowsKeepTheReadableEntriesBesideTheError(t *testing.T) {
	ctx := context.Background()
	rules := config.Defaults().Rules()
	q := app.Queuer{Rules: rules, Backend: fake.New(), Queue: partQueue{memory.NewQueue(rules)}, Clock: clock.NewFake(time.Unix(0, 0)),
		Names: func(context.Context, []string) map[string]string { return nil }}
	if _, err := q.Add(ctx, backend.PaneRef{Host: backend.LocalHost, Pane: "block:a"}, app.Caller{}, "x"); err != nil {
		t.Fatal(err)
	}
	rows, err := q.Rows(ctx)
	if !errors.Is(err, store.ErrUnreadablePane) || len(rows) != 1 {
		t.Fatalf("%+v %v", rows, err)
	}
}
