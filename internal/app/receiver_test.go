package app_test

import (
	"context"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

func TestAReceivedSenderIsKnownByThisMachinesNameForItsID(t *testing.T) {
	cfg := config.Defaults()
	cfg.Host.Name = "me"
	hosts := &remote.Fake{
		HostLabels: []string{"work"},
		IDs:        map[string]backend.ServerID{"": {Host: "h-me", Instance: "i0"}, "work": {Host: "h-b", Instance: "i1"}},
	}
	r := app.Receiver{Directory: remote.Directory{Config: cfg, Hosts: hosts, Routes: &remote.MemoryRoutes{}}}
	got, err := r.Admit(context.Background(), remote.Origin{Host: "me", ID: "h-b", Pane: "block:far", Label: "orch"})
	want := remote.Origin{Host: "work", ID: "h-b", Pane: "block:far", Label: "orch"}
	if err != nil || got.From != want || got.Claimed != "me" {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
}
