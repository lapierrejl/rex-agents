//go:build unix

package file

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// Prune removes every pane directory that holds no open mailbox and has not
// been written for KeepClosed, and returns those panes. The watcher calls it
// now and then. A send to a pruned pane would make a fresh open mailbox, so
// the CLI resolves the pane against Rex before sending; the store does not.
func (s *Store) Prune(ctx context.Context) ([]backend.PaneRef, error) {
	// What an interrupted or failed removal left.
	s.report(os.RemoveAll(s.prunedRoot()))
	dirs, err := s.paneDirs()
	if err != nil {
		return nil, err
	}
	var pruned []backend.PaneRef
	for _, dir := range dirs {
		if !s.expired(dir) {
			continue
		}
		p, ok, err := s.prune(ctx, dir)
		if err != nil {
			return pruned, err
		}
		if ok {
			pruned = append(pruned, p)
		}
	}
	return pruned, nil
}

// Panes are the panes the store holds anything for, in pane directory order.
// A pane that cannot be read is left out and named in the error, which comes
// with the others.
func (s *Store) Panes(context.Context) ([]backend.PaneRef, error) {
	dirs, err := s.paneDirs()
	if err != nil {
		return nil, err
	}
	var out []backend.PaneRef
	var bad []error
	for _, dir := range dirs {
		m, ok, err := readMeta(dir)
		if err != nil {
			bad = append(bad, unreadable(err))
			continue
		}
		if ok {
			out = append(out, m.Pane.ref())
		}
	}
	return out, errors.Join(bad...)
}

// expired reads without the lock; prune checks again under it.
func (s *Store) expired(dir string) bool {
	m, ok, err := readMeta(dir)
	if err != nil || !ok || s.o.Clock.Now().Sub(m.TouchedAt) < s.o.KeepClosed {
		return false
	}
	var d mailDoc
	ok, err = load(filepath.Join(dir, mailFile), &d)
	if err != nil {
		return false
	}
	if ok {
		return d.Closed
	}
	// No mailbox: only marks or a queue. Waiting entries are live work, so a
	// pane that holds any is kept however long it has been quiet.
	var q queueDoc
	if _, err := load(filepath.Join(dir, queueFile), &q); err != nil {
		return false
	}
	return len(q.Entries) == 0
}

func (s *Store) prune(ctx context.Context, dir string) (backend.PaneRef, bool, error) {
	unlock, err := s.lock(ctx, dir)
	if errors.Is(err, os.ErrNotExist) {
		return backend.PaneRef{}, false, nil // another Prune won
	}
	if err != nil {
		return backend.PaneRef{}, false, err
	}
	defer unlock()
	if !s.expired(dir) {
		return backend.PaneRef{}, false, nil
	}
	m, _, _ := readMeta(dir)
	aside, err := s.setAside(dir)
	if err != nil {
		return backend.PaneRef{}, false, err
	}
	s.report(s.removeAll(aside))
	return m.Pane.ref(), true, nil
}

// setAside moves a pane's directory out of panes/ and returns what to remove.
// Removing it in place would take .lock first, and a writer could then make a
// new one and save into the directory being removed.
func (s *Store) setAside(dir string) (string, error) {
	if err := os.MkdirAll(s.prunedRoot(), dirMode); err != nil {
		return "", err
	}
	aside, err := os.MkdirTemp(s.prunedRoot(), "")
	if err != nil {
		return "", err
	}
	return aside, os.Rename(dir, filepath.Join(aside, "pane"))
}
