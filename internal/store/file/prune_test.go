package file_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/file"
	"github.com/lapierrejl/rex-agents/internal/store/storetest"
)

// quietPane is a store holding one closed pane Prune will remove.
func quietPane(t *testing.T) (string, *file.Store) {
	t.Helper()
	dir := t.TempDir()
	clk := clock.NewFake(storetest.T0)
	s := open(t, dir, roomy(), clk)
	send(t, s.Mail(), storetest.PaneA, "old")
	if err := s.Mail().Close(ctx, storetest.PaneA, clk.Now()); err != nil {
		t.Fatal(err)
	}
	clk.Advance(config.Defaults().Limits.MailKeepClosed.Std())
	return dir, s
}

// A writer can arrive once a removal has taken the files, .lock with them, and
// not yet the directory.
func TestAWriteMadeWhilePruneRemovesThePaneIsKept(t *testing.T) {
	_, s := quietPane(t)
	s.SetRemoveAll(func(path string) error {
		err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				err = os.Remove(p)
			}
			return err
		})
		if err != nil {
			return err
		}
		if _, err := s.Mail().Send(ctx, storetest.PaneA, store.Message{Subject: "new"}); err != nil {
			t.Fatalf("send during the removal: %v", err)
		}
		return os.RemoveAll(path)
	})
	if got := must(s.Prune(ctx)); len(got) != 1 {
		t.Fatalf("pruned %v", got)
	}
	got := must(s.Mail().Unread(ctx, storetest.PaneA))
	if len(got) != 1 || got[0].Subject != "new" {
		t.Fatalf("unread = %+v, want the message sent during the removal", got)
	}
}

func TestALaterPruneRemovesWhatAnInterruptedOneLeft(t *testing.T) {
	dir, s := quietPane(t)
	s.SetRemoveAll(func(string) error { return errors.New("stopped here") })
	// The error is the first Prune's own; what it leaves is what matters.
	_, _ = s.Prune(ctx)
	s.SetRemoveAll(os.RemoveAll)
	must(s.Prune(ctx))
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == "mail.json" {
			t.Errorf("left behind: %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
