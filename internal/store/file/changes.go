//go:build unix

package file

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/fsnotify/fsnotify"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// fingerprint changes whenever save renames a new file into place.
type fingerprint struct {
	mod, size int64
	ino       uint64
}

func fingerprintOf(path string) (fingerprint, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return fingerprint{}, false
	}
	fp := fingerprint{mod: fi.ModTime().UnixNano(), size: fi.Size()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		fp.ino = uint64(st.Ino)
	}
	return fp, true
}

func watched(name string) bool { return name == mailFile || name == queueFile || name == marksFile }

// paneOf reads the pane a mail or queue file belongs to from its pane.json.
func paneOf(path string) (backend.PaneRef, bool) {
	m, ok, err := readMeta(filepath.Dir(path))
	return m.Pane.ref(), ok && err == nil
}

// pending holds panes waiting to be sent: a pane changed twice before the
// receiver caught up is sent once.
type pending struct {
	mu     sync.Mutex
	set    map[backend.PaneRef]bool
	order  []backend.PaneRef
	wakeup chan struct{}
}

func (q *pending) add(p backend.PaneRef) {
	q.mu.Lock()
	if !q.set[p] {
		q.set[p] = true
		q.order = append(q.order, p)
	}
	q.mu.Unlock()
	select {
	case q.wakeup <- struct{}{}:
	default:
	}
}

func (q *pending) take() (backend.PaneRef, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.order) == 0 {
		return backend.PaneRef{}, false
	}
	p := q.order[0]
	q.order = q.order[1:]
	delete(q.set, p)
	return p, true
}

// Changes reports panes whose mail, queue or marks file was written, by fsnotify on
// panes/ and by a rescan every Rescan as the backstop for missed events. It
// first reports every pane that already has such a file, so a restarted
// watcher misses nothing written while it was down. The channel closes when
// ctx ends.
func (s *Store) Changes(ctx context.Context) <-chan backend.PaneRef {
	out := make(chan backend.PaneRef)
	q := &pending{set: map[backend.PaneRef]bool{}, wakeup: make(chan struct{}, 1)}
	tick := make(chan struct{}, 1)

	var w *fsnotify.Watcher
	// If fsnotify cannot start, the rescan alone still delivers.
	if nw, err := fsnotify.NewWatcher(); err == nil {
		w = nw
		// The first rescan reports the panes already there; reporting them
		// here too would send each twice.
		s.watchTree(w, s.panesRoot())
	}
	var events <-chan fsnotify.Event
	var errs <-chan error
	if w != nil {
		events, errs = w.Events, w.Errors
	}

	go func() {
		defer close(out)
		for {
			p, ok := q.take()
			if !ok {
				select {
				case <-q.wakeup:
					continue
				case <-ctx.Done():
					return
				}
			}
			select {
			case out <- p:
			case <-ctx.Done():
				return
			}
		}
	}()

	go func() {
		if w != nil {
			defer w.Close()
		}
		seen := map[string]fingerprint{}
		arm := func() clock.Timer {
			return s.o.Clock.AfterFunc(s.o.Rescan, func() {
				select {
				case tick <- struct{}{}:
				default:
				}
			})
		}
		s.rescan(q, seen)
		timer := arm()
		defer func() { timer.Stop() }()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				s.onEvent(w, q, ev)
			case err, ok := <-errs:
				if !ok {
					return
				}
				s.report(err)
			case <-tick:
				s.rescan(q, seen)
				timer = arm()
			}
		}
	}()
	return out
}

// watchTree watches dir and every directory under it, and returns the panes
// whose watched files are already there.
func (s *Store) watchTree(w *fsnotify.Watcher, dir string) []backend.PaneRef {
	var found []backend.PaneRef
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			s.report(err)
			return nil
		}
		if strings.HasPrefix(d.Name(), tmpPrefix) {
			return nil
		}
		if d.IsDir() {
			s.report(w.Add(path))
		} else if watched(d.Name()) {
			if p, ok := paneOf(path); ok {
				found = append(found, p)
			}
		}
		return nil
	})
	return found
}

func (s *Store) onEvent(w *fsnotify.Watcher, q *pending, ev fsnotify.Event) {
	if ev.Has(fsnotify.Create) {
		if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() {
			for _, p := range s.watchTree(w, ev.Name) {
				q.add(p)
			}
			return
		}
	}
	if watched(filepath.Base(ev.Name)) && !ev.Has(fsnotify.Chmod) {
		if p, ok := paneOf(ev.Name); ok {
			q.add(p)
		}
	}
}

// rescan reports every pane whose mail, queue or marks file differs from the last scan.
func (s *Store) rescan(q *pending, seen map[string]fingerprint) {
	dirs, err := s.paneDirs()
	if err != nil {
		s.report(err)
		return
	}
	present := map[string]bool{}
	defer func() {
		for path := range seen {
			if !present[path] {
				delete(seen, path)
			}
		}
	}()
	for _, dir := range dirs {
		for _, name := range []string{mailFile, queueFile, marksFile} {
			path := filepath.Join(dir, name)
			fp, ok := fingerprintOf(path)
			if !ok {
				continue
			}
			present[path] = true
			if seen[path] == fp {
				continue
			}
			seen[path] = fp
			if p, ok := paneOf(path); ok {
				q.add(p)
			}
		}
	}
}

var _ store.Changes = (*Store)(nil)
