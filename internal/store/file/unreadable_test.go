package file_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/storetest"
)

func TestOneUnreadablePaneLeavesTheOthersWorking(t *testing.T) {
	for _, name := range []string{"queue.json", "pane.json"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := open(t, dir, roomy(), clock.Real{})
			q := s.Queue()
			bad := must(q.Add(ctx, storetest.PaneA, entryText("lost")))
			path := paneFile(t, dir, name)
			if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
			good := must(q.Add(ctx, storetest.PaneB, entryText("kept")))

			all, err := q.ListAll(ctx)
			if !errors.Is(err, store.ErrUnreadablePane) || !strings.Contains(err.Error(), path) {
				t.Fatalf("list of all: err = %v, want it to name %s", err, path)
			}
			if len(all) != 1 || all[0].Entry.ID != good.ID {
				t.Fatalf("list of all = %+v, want %s only", all, good.ID)
			}
			if _, e, _, err := q.Find(ctx, good.ID); err != nil || e.ID != good.ID {
				t.Fatalf("find of a readable entry = %+v, %v", e, err)
			}
			typed := good.MarkTyped(storetest.T0)
			if err := q.Claim(ctx, typed); err != nil {
				t.Fatalf("claim: %v", err)
			}
			if err := q.Update(ctx, typed); err != nil {
				t.Fatalf("update: %v", err)
			}
			if _, _, err := q.Remove(ctx, good.ID, store.Taken, storetest.T0); err != nil {
				t.Fatalf("remove: %v", err)
			}

			// An id no readable pane holds may be in the unreadable file.
			_, _, _, findErr := q.Find(ctx, bad.ID)
			_, _, removeErr := q.Remove(ctx, bad.ID, store.Removed, storetest.T0)
			for what, err := range map[string]error{
				"find": findErr, "remove": removeErr,
				"update": q.Update(ctx, bad), "claim": q.Claim(ctx, bad),
			} {
				if !errors.Is(err, store.ErrUnreadablePane) || errors.Is(err, store.ErrNoEntry) {
					t.Errorf("%s = %v, want the read error", what, err)
				}
			}
			if raw, err := os.ReadFile(path); err != nil || string(raw) != "{not json" {
				t.Fatalf("the unreadable file is now %q, %v", raw, err)
			}
		})
	}
}

func TestPanesLeavesOutAnUnreadablePane(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	send(t, s.Mail(), storetest.PaneA, "a")
	path := paneFile(t, dir, "pane.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Marks().Update(ctx, storetest.PaneB, func(core.Marks) (core.Marks, error) { return core.Marks{}, nil }); err != nil {
		t.Fatal(err)
	}
	got, err := s.Panes(ctx)
	if !errors.Is(err, store.ErrUnreadablePane) || !strings.Contains(err.Error(), filepath.Dir(path)) {
		t.Fatalf("err = %v, want it to name the pane", err)
	}
	if len(got) != 1 || got[0] != storetest.PaneB {
		t.Fatalf("panes = %v", got)
	}
}
