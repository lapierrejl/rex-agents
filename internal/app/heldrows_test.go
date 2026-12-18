package app

import (
	"context"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

func TestHeldRowsGoByNameNamedFilesFirstThenOldestFirst(t *testing.T) {
	ctx := context.Background()
	o := memory.NewOutbox(config.Defaults().Rules())
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	for _, m := range []store.HeldMail{
		{ID: "pc1", Host: "pc", For: store.ForName("pc"), HeldAt: t0},
		{ID: "mac-id", Host: "mac", For: store.ForID("h-mac"), HeldAt: t0.Add(-2 * time.Hour)},
		{ID: "mac1", Host: "mac", For: store.ForName("mac"), HeldAt: t0.Add(-time.Hour), LastTry: t0},
		{ID: "mac2", Host: "mac", For: store.ForName("mac"), HeldAt: t0},
	} {
		if err := o.Hold(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := HeldRows(ctx, o)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if err != nil || len(ids) != 4 || ids[0] != "mac1" || ids[1] != "mac2" || ids[2] != "mac-id" || ids[3] != "pc1" {
		t.Fatalf("%v %v", ids, err)
	}
	if rows[2].HostID != "h-mac" || rows[0].HostID != "" {
		t.Fatalf("host ids: %+v", rows)
	}
	if rows[0].LastTry == nil || !rows[0].LastTry.Equal(t0) || rows[1].LastTry != nil {
		t.Fatalf("a message never tried has a LastTry, or a tried one lost it: %+v", rows[:2])
	}
}
