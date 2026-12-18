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
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

func TestAnEntryFromAMachineKnownByIDIsListedUnderItsNameHereNow(t *testing.T) {
	ctx := context.Background()
	worker := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:w"}
	be := fake.New()
	be.AddPane(worker, "worker", 1)
	rules := config.Defaults().Rules()
	q := app.Queuer{
		Rules: rules, Backend: be, Queue: memory.NewQueue(rules), Clock: clock.NewFake(time.Unix(0, 0)),
		Names: func(_ context.Context, ids []string) map[string]string { return map[string]string{"h-b": "studio"} },
	}
	from := app.Caller{Received: &app.Received{From: remote.Origin{Host: "work", ID: "h-b", Pane: "block:far", Label: "orch"}, Claimed: "b"}}
	e, err := q.Add(ctx, worker, from, "go")
	if err != nil || e.By != "orch@work" || e.ByHostID != "h-b" {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := q.Add(ctx, worker, app.Caller{Received: &app.Received{From: remote.Origin{Host: "c", Pane: "block:c", Label: "w"}}}, "too"); err != nil {
		t.Fatal(err)
	}
	rows, err := q.Rows(ctx)
	if err != nil || len(rows) != 2 || rows[0].Entry.By != "orch@studio" || rows[1].Entry.By != "w@c" || rows[0].Label != "worker" {
		t.Fatalf("%+v %v", rows, err)
	}
}

func TestQueuedWaitJSONAddsTheIDToAJSONObjectFromAWaitThatEnded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply remote.Reply
		ok    bool
	}{
		{"a JSON object", remote.Reply{Stdout: `{"state":"idle"}`}, true},
		{"the wait failed there", remote.Reply{Exit: 2, Stdout: `{"state":"working"}`}, false},
		{"not JSON", remote.Reply{Stdout: "queued q1 for w\n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, ok := app.QueuedWaitJSON(tc.reply, "q1")
			if ok != tc.ok || ok && (out["id"] != "q1" || out["state"] != "idle") {
				t.Fatalf("%v %v", out, ok)
			}
		})
	}
}

func TestQueueRowsAtAPaneOrEveryPane(t *testing.T) {
	ctx := context.Background()
	be := fake.New()
	a := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:a"}
	b := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:b"}
	be.AddPane(a, "a", 1)
	be.AddPane(b, "b", 2)
	rules := config.Defaults().Rules()
	q := app.Queuer{Rules: rules, Backend: be, Queue: memory.NewQueue(rules), Clock: clock.NewFake(time.Unix(0, 0)),
		Names: func(context.Context, []string) map[string]string { return nil }}
	for _, p := range []backend.PaneRef{a, b} {
		if _, err := q.Add(ctx, p, app.Caller{}, "x"); err != nil {
			t.Fatal(err)
		}
	}
	loc := app.Locator{Local: be}
	if rows, err := q.RowsAt(ctx, loc, app.Located{Route: app.PaneHere}); err != nil || len(rows) != 2 {
		t.Fatalf("no pane named: %+v %v", rows, err)
	}
	if rows, err := q.RowsAt(ctx, loc, app.Located{Route: app.PaneHere, Query: "b"}); err != nil || len(rows) != 1 || rows[0].Label != "b" {
		t.Fatalf("pane b: %+v %v", rows, err)
	}
	var missing *app.PaneError
	if _, err := q.RowsAt(ctx, loc, app.Located{Route: app.PaneHere, Query: "zz"}); !errors.As(err, &missing) {
		t.Fatalf("no such pane: %v", err)
	}
}
