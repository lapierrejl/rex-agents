package file

import (
	"context"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// The rescan alone delivers when fsnotify cannot start.
func TestRescanReportsEachWriteOnce(t *testing.T) {
	ctx := context.Background()
	s, err := Open(OptionsFrom(config.Defaults(), t.TempDir(), clock.NewFake(time.Unix(0, 0)), func(error) {}))
	if err != nil {
		t.Fatal(err)
	}
	q := &pending{set: map[backend.PaneRef]bool{}, wakeup: make(chan struct{}, 1)}
	seen := map[string]fingerprint{}
	reported := func() []backend.PaneRef {
		s.rescan(q, seen)
		var got []backend.PaneRef
		for p, ok := q.take(); ok; p, ok = q.take() {
			got = append(got, p)
		}
		return got
	}
	a := backend.PaneRef{Host: "local", Session: "s", Pane: "block:a"}
	b := backend.PaneRef{Host: "local", Session: "s", Pane: "block:b"}
	if _, err := s.Mail().Send(ctx, a, store.Message{Subject: "a"}); err != nil {
		t.Fatal(err)
	}
	if got := reported(); len(got) != 1 || got[0] != a {
		t.Fatalf("first scan reported %v, want %v", got, a)
	}
	if got := reported(); len(got) != 0 {
		t.Fatalf("a scan with nothing new reported %v", got)
	}
	if _, err := s.Queue().Add(ctx, b, core.Entry{Text: "q"}); err != nil {
		t.Fatal(err)
	}
	if got := reported(); len(got) != 1 || got[0] != b {
		t.Fatalf("scan after a queue write reported %v, want %v", got, b)
	}
}
