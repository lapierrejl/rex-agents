//go:build unix

// Package file is the on-disk store: one directory per pane under the state
// dir, so the CLI that writes and the watcher that reads can be separate
// processes. See docs/DESIGN.md §5.
package file

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Version is the file format this build writes. A file with a higher version
// is refused.
const Version = 1

const (
	panesDir  = "panes"
	prunedDir = "pruned" // outside panes/, so nothing lists or watches it
	lockName  = ".lock"
	mailFile  = "mail.json"
	queueFile = "queue.json"
	marksFile = "marks.json"
	tmpPrefix = ".tmp-"
	metaFile  = "pane.json"
	maxName   = 255
	dirMode   = 0o700
	fileMode  = 0o600
)

// VersionError is a file written by a newer rex-agents.
type VersionError struct {
	Path         string
	Found, Known int
}

func (e *VersionError) Error() string {
	return fmt.Sprintf("%s is format version %d but this rex-agents reads up to %d: upgrade rex-agents", e.Path, e.Found, e.Known)
}

// Options come from config; OptionsFrom builds them.
type Options struct {
	Dir        string
	Rules      core.Rules
	Rescan     time.Duration // backstop scan interval for Changes
	KeepClosed time.Duration // how long a pane with no open mailbox is kept before Prune
	LockRetry  time.Duration // pause between tries for a busy lock
	Clock      clock.Clock
	// OnError receives errors the store cannot return to a caller: watcher
	// errors and directories Changes could not watch.
	OnError func(error)
}

func OptionsFrom(c config.Config, dir string, clk clock.Clock, onError func(error)) Options {
	return Options{
		Dir:        dir,
		Rules:      c.Rules(),
		Rescan:     c.Timing.StoreRescan.Std(),
		KeepClosed: c.Limits.MailKeepClosed.Std(),
		LockRetry:  c.Timing.LockRetry.Std(),
		Clock:      clk,
		OnError:    onError,
	}
}

// Store is one state dir. Mail, Queue and Marks are views of it.
type Store struct {
	o         Options
	removeAll func(string) error // a test acts while a pane is being removed
}

func Open(o Options) (*Store, error) {
	switch {
	case !filepath.IsAbs(o.Dir):
		return nil, fmt.Errorf("store: state dir %q is not an absolute path", o.Dir)
	case o.Clock == nil:
		return nil, errors.New("store: no clock")
	}
	if err := os.MkdirAll(filepath.Join(o.Dir, panesDir), dirMode); err != nil {
		return nil, err
	}
	return &Store{o: o, removeAll: os.RemoveAll}, nil
}

func (s *Store) report(err error) {
	if err != nil {
		s.o.OnError(err)
	}
}

func (s *Store) panesRoot() string { return filepath.Join(s.o.Dir, panesDir) }

func (s *Store) prunedRoot() string { return filepath.Join(s.o.Dir, prunedDir) }

// encodeName makes an id safe as one path element on a case-insensitive
// filesystem: only lower-case letters, digits, '-', '_' and a non-leading '.'
// stay; every other byte (':' of "block:", '/', '%', upper case) becomes %XX.
// The result is one directory name, so it must fit the file name limit.
func encodeName(s string) (string, error) {
	if s == "" {
		return "", errors.New("store: empty host or pane id")
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' && i > 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	if b.Len() > maxName {
		return "", fmt.Errorf("store: pane id %q is too long for a directory name", s)
	}
	return b.String(), nil
}

func (s *Store) paneDir(p backend.PaneRef) (string, error) {
	h, err := encodeName(p.Host)
	if err != nil {
		return "", err
	}
	n, err := encodeName(p.Pane)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.panesRoot(), h, n), nil
}

// paneDirs lists every pane directory.
func (s *Store) paneDirs() ([]string, error) {
	var out []string
	hosts, err := os.ReadDir(s.panesRoot())
	if err != nil {
		return nil, err
	}
	for _, h := range hosts {
		if !h.IsDir() || strings.HasPrefix(h.Name(), ".") {
			continue
		}
		panes, err := os.ReadDir(filepath.Join(s.panesRoot(), h.Name()))
		if err != nil {
			return nil, err
		}
		for _, p := range panes {
			if p.IsDir() && !strings.HasPrefix(p.Name(), ".") {
				out = append(out, filepath.Join(s.panesRoot(), h.Name(), p.Name()))
			}
		}
	}
	return out, nil
}

// lock takes an exclusive flock on dir/.lock, retrying every LockRetry until
// ctx ends. The kernel releases it if the process dies. If Prune removed dir
// while we waited, we hold a lock on an unlinked file, so we try again against
// whatever is at the path now (os.ErrNotExist if nothing is).
func (s *Store) lock(ctx context.Context, dir string) (unlock func(), err error) {
	path := filepath.Join(dir, lockName)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
		if err != nil {
			return nil, err
		}
		for {
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
				break
			}
			t := time.NewTimer(s.o.LockRetry)
			select {
			case <-ctx.Done():
				t.Stop()
				f.Close()
				return nil, ctx.Err()
			case <-t.C:
			}
		}
		if err != nil {
			f.Close()
			return nil, err
		}
		held, err1 := f.Stat()
		current, err2 := os.Stat(path)
		if err1 == nil && err2 == nil && os.SameFile(held, current) {
			return func() { f.Close() }, nil
		}
		f.Close()
	}
}

// unreadable marks a failure to read one pane's files; err names the file.
func unreadable(err error) error { return fmt.Errorf("%w: %w", store.ErrUnreadablePane, err) }

// load reads a versioned document; ok is false when the file does not exist.
func load(path string, into any) (ok bool, err error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var h struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	if h.Version > Version {
		return false, &VersionError{Path: path, Found: h.Version, Known: Version}
	}
	if h.Version < 1 {
		return false, fmt.Errorf("%s: missing or invalid version", path)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return true, nil
}

// save replaces path with doc via a temp file in the same directory, so a
// reader sees the old or the new file, never half of one.
func save(path string, doc any) error {
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, tmpPrefix+"*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(raw)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return werr
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// paneJSON is a PaneRef on disk.
type paneJSON struct {
	Host    string `json:"host"`
	Session string `json:"session,omitempty"`
	Pane    string `json:"pane"`
}

func toJSON(p backend.PaneRef) paneJSON { return paneJSON{p.Host, p.Session, p.Pane} }
func (p paneJSON) ref() backend.PaneRef {
	return backend.PaneRef{Host: p.Host, Session: p.Session, Pane: p.Pane}
}

// metaDoc is pane.json: the pane's identity, as first recorded, and when it
// was last written. A pane is host and pane id; the session of the caller that
// first wrote it is kept only so List and Changes can hand a full ref back.
type metaDoc struct {
	Version   int       `json:"version"`
	Pane      paneJSON  `json:"pane"`
	TouchedAt time.Time `json:"touched_at"`
}

func readMeta(dir string) (metaDoc, bool, error) {
	var m metaDoc
	ok, err := load(filepath.Join(dir, metaFile), &m)
	return m, ok, err
}

// withPane runs fn under the pane's lock with its directory made and its
// pane.json brought up to date. Reads that need no lock use load directly,
// since save is atomic.
func (s *Store) withPane(ctx context.Context, p backend.PaneRef, fn func(dir string) error) error {
	dir, err := s.paneDir(p)
	if err != nil {
		return err
	}
	var unlock func()
	for {
		if err := os.MkdirAll(dir, dirMode); err != nil {
			return err
		}
		unlock, err = s.lock(ctx, dir)
		if !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	if err != nil {
		return err
	}
	defer unlock()
	m, _, err := readMeta(dir)
	if err != nil {
		return err
	}
	if m.Pane.Host == "" {
		m.Pane = toJSON(p)
	}
	m.Version, m.TouchedAt = Version, s.o.Clock.Now()
	if err := save(filepath.Join(dir, metaFile), m); err != nil {
		return err
	}
	return fn(dir)
}

func (s *Store) rootLocked(ctx context.Context, fn func() error) error {
	unlock, err := s.lock(ctx, s.o.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}
