//go:build unix

package file_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store/file"
	"github.com/lapierrejl/rex-agents/internal/store/storetest"
)

const patience = 10 * time.Second

func recv(t *testing.T, ch <-chan backend.PaneRef) backend.PaneRef {
	t.Helper()
	select {
	case p, ok := <-ch:
		if !ok {
			t.Fatal("Changes closed")
		}
		return p
	case <-time.After(patience):
		t.Fatal("no change reported")
	}
	return backend.PaneRef{}
}

func quiet(t *testing.T, ch <-chan backend.PaneRef) {
	t.Helper()
	select {
	case p := <-ch:
		t.Fatalf("unexpected change for %+v", p)
	case <-time.After(300 * time.Millisecond):
	}
}

func openWith(t *testing.T, dir string, clk clock.Clock) *file.Store {
	t.Helper()
	o := file.OptionsFrom(config.Defaults(), dir, clk, func(error) {})
	o.Rules = roomy()
	s, err := file.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The fake clock never moves, so only fsnotify can report these writes.
func TestChangesSeesAnotherProcessWriteWithoutRescan(t *testing.T) {
	dir := t.TempDir()
	s := openWith(t, dir, clock.NewFake(storetest.T0))
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := s.Changes(c)
	quiet(t, ch)

	cmd := child(dir, "count", "w")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, ch); got != storetest.PaneA {
		t.Fatalf("pane = %+v", got)
	}
}

func TestChangesStartsWithPanesAlreadyWritten(t *testing.T) {
	dir := t.TempDir()
	s := openWith(t, dir, clock.NewFake(storetest.T0))
	send(t, s.Mail(), storetest.PaneA, "a")
	c, cancel := context.WithCancel(ctx)
	ch := s.Changes(c)
	if got := recv(t, ch); got != storetest.PaneA {
		t.Fatalf("pane = %+v", got)
	}
	// One write is one report: the startup walk and the first rescan must not
	// both announce it.
	quiet(t, ch)
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("unexpected change")
		}
	case <-time.After(patience):
		t.Fatal("Changes did not close after cancel")
	}
}

func TestChangesReportsADirectoryItCannotWatch(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var errs []error
	o := file.OptionsFrom(config.Defaults(), dir, clock.NewFake(storetest.T0), func(err error) { mu.Lock(); errs = append(errs, err); mu.Unlock() })
	o.Rules = roomy()
	s, err := file.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	send(t, s.Mail(), storetest.PaneA, "a")
	hidden := filepath.Dir(paneFile(t, dir, "mail.json"))
	if err := os.Chmod(hidden, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(hidden, 0o700)

	c, cancel := context.WithCancel(ctx)
	defer cancel()
	s.Changes(c)
	mu.Lock()
	defer mu.Unlock()
	if len(errs) == 0 {
		t.Fatal("an unwatchable directory went unreported")
	}
}

func TestChangesReportsAMarksWrite(t *testing.T) {
	s := openWith(t, t.TempDir(), clock.NewFake(storetest.T0))
	if err := s.Marks().Update(ctx, storetest.PaneA, func(core.Marks) (core.Marks, error) { return core.Marks{NoticeMark: 1}, nil }); err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := s.Changes(c)
	if got := recv(t, ch); got != storetest.PaneA {
		t.Fatalf("pane = %+v", got)
	}
	quiet(t, ch)
	if err := s.Marks().Update(ctx, storetest.PaneA, func(m core.Marks) (core.Marks, error) { m.TurnEndedAt = storetest.T0; return m, nil }); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, ch); got != storetest.PaneA {
		t.Fatalf("pane = %+v", got)
	}
}

// A new mtime reaches fsnotify only as a Chmod, which Changes ignores, so the
// timed rescan is what reports it.
func TestChangesRescanReportsWhatEventsMiss(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(storetest.T0)
	s := openWith(t, dir, clk)
	send(t, s.Mail(), storetest.PaneA, "a")
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := s.Changes(c)
	if got := recv(t, ch); got != storetest.PaneA {
		t.Fatalf("pane = %+v", got)
	}
	var files []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == "mail.json" {
			files = append(files, path)
		}
		return err
	})
	if err != nil || len(files) != 1 {
		t.Fatalf("%v %v", files, err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(files[0], later, later); err != nil {
		t.Fatal(err)
	}
	quiet(t, ch)
	clk.Advance(config.Defaults().Timing.StoreRescan.Std())
	if got := recv(t, ch); got != storetest.PaneA {
		t.Fatalf("pane = %+v", got)
	}
}
