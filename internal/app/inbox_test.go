package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var worker = backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:worker"}

func inbox(be *fake.Fake) Inbox {
	cfg := config.Defaults()
	cfg.Hosts = map[string]config.Host{"mac": {Server: "unix:///mac"}}
	return Inbox{
		Locator: Locator{Destination: Destination{Config: cfg, Directory: directory(cfg)}, Local: be},
		Mail:    memory.NewMail(),
		Clock:   clock.NewFake(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)),
	}
}

func TestMailboxIsThePaneNamedHereOrTheCallersOwn(t *testing.T) {
	ctx := context.Background()
	be := fake.New()
	be.AddPane(pane, "orch", 1)
	be.AddPane(worker, "worker", 2)
	in := inbox(be)
	if _, err := in.Mailbox(ctx, ""); !errors.Is(err, ErrNotInPane) {
		t.Fatalf("outside a pane: %v", err)
	}
	be.SetSelf(pane)
	if got, err := in.Mailbox(ctx, ""); err != nil || got.Key() != pane.Key() {
		t.Fatalf("no -w: %v %v", got, err)
	}
	if got, err := in.Mailbox(ctx, "worker"); err != nil || got.Key() != worker.Key() {
		t.Fatalf("-w worker: %v %v", got, err)
	}
	var elsewhere *ElsewhereError
	if _, err := in.Mailbox(ctx, "worker@mac"); !errors.As(err, &elsewhere) || elsewhere.Host != "mac" {
		t.Fatalf("another machine's pane: %v", err)
	}
	var missing *PaneError
	if _, err := in.Mailbox(ctx, "nobody"); !errors.As(err, &missing) {
		t.Fatalf("no such pane: %v", err)
	}
}

func TestReadMarksMessagesReadOnlyOnceTheyWereShown(t *testing.T) {
	ctx := context.Background()
	in := inbox(fake.New())
	if _, err := in.Mail.Send(ctx, worker, store.Message{Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("broken pipe")
	if err := in.Read(ctx, worker, func([]store.Message, time.Time) error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("%v", err)
	}
	if left, _ := in.Mail.Unread(ctx, worker); len(left) != 1 {
		t.Fatalf("marked read without being shown: %v", left)
	}
	var shown []store.Message
	var at time.Time
	if err := in.Read(ctx, worker, func(m []store.Message, now time.Time) error { shown, at = m, now; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(shown) != 1 || shown[0].Subject != "s" || !at.Equal(in.Clock.Now()) {
		t.Fatalf("shown %v at %v", shown, at)
	}
	if left, _ := in.Mail.Unread(ctx, worker); len(left) != 0 {
		t.Fatalf("still unread after it was shown: %v", left)
	}
}
