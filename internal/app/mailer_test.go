package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

func TestMailResentByAnUpgradedMachineIsStoredOnce(t *testing.T) {
	ctx := context.Background()
	worker := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:w"}
	be := fake.New()
	be.AddPane(worker, "worker", 1)
	mail := memory.NewMail()
	m := app.Mailer{Rules: config.Defaults().Rules(), Locator: app.Locator{Local: be}, Mail: mail, Clock: clock.NewFake(time.Unix(0, 0))}
	sent := func(from remote.Origin, claimed string) uint64 {
		t.Helper()
		_, id, err := m.Send(ctx, app.Caller{Received: &app.Received{From: from, Claimed: claimed}}, core.Target{Query: "worker"}, app.Letter{Subject: "s", Body: "b"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Stored first from an older rex-agents, by the name it gave itself.
	first := sent(remote.Origin{Host: "b", Pane: "block:far", Label: "orch", MessageID: "m1"}, "b")
	// Its retry after the upgrade is known by its id, under this machine's name for it.
	again := sent(remote.Origin{Host: "work", ID: "h-b", Pane: "block:far", Label: "orch", MessageID: "m1"}, "b")
	if again != first {
		t.Fatalf("the retry was stored again as #%d", again)
	}
	got, _ := mail.Unread(ctx, worker)
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestShownSendersUsesTheNameHereNowForASenderKnownByID(t *testing.T) {
	msgs := []store.Message{
		{ID: 1, From: store.Sender{Pane: backend.PaneRef{Host: "work", Pane: "block:far"}, HostID: "h-b"}},
		{ID: 2, From: store.Sender{Pane: backend.PaneRef{Host: "c", Pane: "block:c"}}},
	}
	got := app.ShownSenders(msgs, func([]string) map[string]string { return map[string]string{"h-b": "studio"} })
	if got[0].From.Host() != "studio" || got[1].From.Host() != "c" || msgs[0].From.Host() != "work" {
		t.Fatalf("%+v", got)
	}
}
