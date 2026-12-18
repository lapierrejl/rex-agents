// Package memory is the in-memory store used by tests.
package memory

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

type mailbox struct {
	msgs   []store.Message
	closed bool
}

type Mail struct {
	mu    sync.Mutex
	boxes map[backend.PaneKey]*mailbox
}

func NewMail() *Mail { return &Mail{boxes: map[backend.PaneKey]*mailbox{}} }

func (m *Mail) box(p backend.PaneRef) *mailbox {
	b := m.boxes[p.Key()]
	if b == nil {
		b = &mailbox{}
		m.boxes[p.Key()] = b
	}
	return b
}

func (m *Mail) Send(_ context.Context, to backend.PaneRef, msg store.Message) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(to)
	for _, old := range b.msgs {
		if msg.Duplicate(old) {
			return old.ID, nil
		}
	}
	if b.closed {
		return 0, store.ErrUndeliverable
	}
	msg.ID = uint64(len(b.msgs) + 1)
	b.msgs = append(b.msgs, msg)
	return msg.ID, nil
}

func (m *Mail) Unread(_ context.Context, p backend.PaneRef) ([]store.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.Message
	for _, msg := range m.box(p).msgs {
		if msg.ReadAt.IsZero() {
			out = append(out, msg)
		}
	}
	return out, nil
}

func (m *Mail) MarkRead(_ context.Context, p backend.PaneRef, ids []uint64, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.box(p)
	for _, id := range ids {
		if id == 0 || int(id) > len(b.msgs) {
			return fmt.Errorf("no message %d", id)
		}
	}
	for _, id := range ids {
		b.msgs[id-1].ReadAt = at
	}
	return nil
}

func (m *Mail) Close(_ context.Context, p backend.PaneRef, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.box(p).closed = true
	return nil
}

func (m *Mail) Summary(ctx context.Context, p backend.PaneRef) (core.MailSummary, error) {
	m.mu.Lock()
	closed := m.box(p).closed
	m.mu.Unlock()
	if closed {
		return core.MailSummary{Closed: true}, nil
	}
	unread, _ := m.Unread(ctx, p)
	var s core.MailSummary
	for _, msg := range unread {
		s.Unread = append(s.Unread, core.MailItem{ID: msg.ID, Sender: msg.From.Label, Host: msg.From.Host(), HostID: msg.From.HostID, SentAt: msg.SentAt})
	}
	return s, nil
}

type queued struct {
	pane  backend.PaneRef // as first recorded for the pane
	entry core.Entry
}

type Queue struct {
	mu       sync.Mutex
	rules    core.Rules
	next     int
	items    []queued
	first    map[backend.PaneKey]backend.PaneRef
	finished map[backend.PaneKey][]store.Finished
}

func NewQueue(r core.Rules) *Queue {
	return &Queue{rules: r, first: map[backend.PaneKey]backend.PaneRef{}, finished: map[backend.PaneKey][]store.Finished{}}
}

func (q *Queue) forPane(p backend.PaneRef) []core.Entry {
	var out []core.Entry
	for _, it := range q.items {
		if it.pane.Key() == p.Key() {
			out = append(out, it.entry)
		}
	}
	return out
}

func (q *Queue) Add(_ context.Context, p backend.PaneRef, e core.Entry) (core.Entry, error) {
	return q.add(p, e, func(items []queued) int { return len(items) })
}

func (q *Queue) AddFirst(_ context.Context, p backend.PaneRef, e core.Entry) (core.Entry, error) {
	return q.add(p, e, func(items []queued) int {
		if i := slices.IndexFunc(items, func(it queued) bool { return it.pane.Key() == p.Key() }); i >= 0 {
			return i
		}
		return len(items)
	})
}

// add inserts e at the index where gives, under the lock.
func (q *Queue) add(p backend.PaneRef, e core.Entry, where func([]queued) int) (core.Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := core.ValidateAdd(q.forPane(p), e.Text, q.rules); err != nil {
		return core.Entry{}, err
	}
	if _, ok := q.first[p.Key()]; !ok {
		q.first[p.Key()] = p
	}
	q.next++
	e.ID = fmt.Sprintf("q%d", q.next)
	e.State = core.EntryWaiting
	q.items = slices.Insert(q.items, where(q.items), queued{q.first[p.Key()], e})
	return e, nil
}

func (q *Queue) List(_ context.Context, p backend.PaneRef) ([]core.Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.forPane(p), nil
}

func (q *Queue) Remove(_ context.Context, id string, how store.Outcome, at time.Time) (backend.PaneRef, core.Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, it := range q.items {
		if it.entry.ID == id {
			q.items = append(q.items[:i], q.items[i+1:]...)
			k := it.pane.Key()
			fs := append(q.finished[k], store.Finished{ID: id, Outcome: how, QueuedAt: it.entry.QueuedAt, TypedAt: it.entry.TypedAt, At: at})
			if n := len(fs) - q.rules.QueueEntries; n > 0 {
				fs = fs[n:]
			}
			q.finished[k] = fs
			return it.pane, it.entry, nil
		}
	}
	return backend.PaneRef{}, core.Entry{}, store.ErrNoEntry
}

func (q *Queue) Finished(_ context.Context, p backend.PaneRef) ([]store.Finished, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.finished[p.Key()]), nil
}

func (q *Queue) Find(_ context.Context, id string) (backend.PaneRef, core.Entry, *store.Finished, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, it := range q.items {
		if it.entry.ID == id {
			return it.pane, it.entry, nil, nil
		}
	}
	for k, fs := range q.finished {
		for _, f := range fs {
			if f.ID == id {
				return q.first[k], core.Entry{}, &f, nil
			}
		}
	}
	return backend.PaneRef{}, core.Entry{}, nil, store.ErrNoEntry
}

func (q *Queue) Update(_ context.Context, e core.Entry) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, it := range q.items {
		if it.entry.ID == e.ID {
			q.items[i].entry = e
			return nil
		}
	}
	return store.ErrNoEntry
}

func (q *Queue) Claim(_ context.Context, e core.Entry) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, it := range q.items {
		if it.entry.ID == e.ID {
			if it.entry.State != core.EntryWaiting {
				return store.ErrNotWaiting
			}
			q.items[i].entry = e
			return nil
		}
	}
	return store.ErrNoEntry
}

// ListAll is ordered like the file store: panes by host then pane id, each
// pane's entries in queue order.
func (q *Queue) ListAll(ctx context.Context) ([]store.PaneEntry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var panes []backend.PaneRef
	seen := map[backend.PaneKey]bool{}
	for _, it := range q.items {
		if !seen[it.pane.Key()] {
			seen[it.pane.Key()] = true
			panes = append(panes, it.pane)
		}
	}
	sort.Slice(panes, func(i, j int) bool {
		a, b := panes[i], panes[j]
		return a.Host < b.Host || a.Host == b.Host && a.Pane < b.Pane
	})
	var out []store.PaneEntry
	for _, pane := range panes {
		for _, e := range q.forPane(pane) {
			out = append(out, store.PaneEntry{Pane: pane, Entry: e})
		}
	}
	return out, nil
}

func (q *Queue) Drop(_ context.Context, p backend.PaneRef) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.items[:0]
	for _, it := range q.items {
		if it.pane.Key() != p.Key() {
			kept = append(kept, it)
		}
	}
	q.items = kept
	delete(q.finished, p.Key())
	return nil
}

type Marks struct {
	mu sync.Mutex
	m  map[backend.PaneKey]core.Marks
}

func NewMarks() *Marks { return &Marks{m: map[backend.PaneKey]core.Marks{}} }

func (s *Marks) Get(_ context.Context, p backend.PaneRef) (core.Marks, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[p.Key()], nil
}

func (s *Marks) Update(_ context.Context, p backend.PaneRef, fn func(core.Marks) (core.Marks, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := fn(s.m[p.Key()])
	if err != nil {
		return err
	}
	s.m[p.Key()] = next
	return nil
}

func (s *Marks) Drop(_ context.Context, p backend.PaneRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, p.Key())
	return nil
}

var (
	_ store.MailStore  = (*Mail)(nil)
	_ store.QueueStore = (*Queue)(nil)
	_ store.MarkStore  = (*Marks)(nil)
)

type Outbox struct {
	mu    sync.Mutex
	limit int
	held  map[store.HeldFor][]store.HeldMail
}

// NewOutbox holds at most r.OutboxMessages messages.
func NewOutbox(r core.Rules) *Outbox {
	return &Outbox{limit: r.OutboxMessages, held: map[store.HeldFor][]store.HeldMail{}}
}

var _ store.Outbox = (*Outbox)(nil)

func (o *Outbox) Hold(_ context.Context, m store.HeldMail) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, ms := range o.held {
		n += len(ms)
	}
	if n >= o.limit {
		return fmt.Errorf("%w: %d messages are held (limits.outbox_messages)", store.ErrOutboxFull, n)
	}
	o.held[m.For] = append(o.held[m.For], m)
	return nil
}

func (o *Outbox) Held(context.Context) (map[store.HeldFor][]store.HeldMail, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := map[store.HeldFor][]store.HeldMail{}
	for h, ms := range o.held {
		if len(ms) > 0 {
			out[h] = append([]store.HeldMail(nil), ms...)
		}
	}
	return out, nil
}

func (o *Outbox) Update(_ context.Context, m store.HeldMail) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i, h := range o.held[m.For] {
		if h.ID == m.ID {
			o.held[m.For][i] = m
			return nil
		}
	}
	return fmt.Errorf("%w: %s for %s", store.ErrNotHeld, m.ID, m.For)
}

func (o *Outbox) Remove(_ context.Context, f store.HeldFor, id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	ms := o.held[f]
	for i, h := range ms {
		if h.ID == id {
			o.held[f] = append(ms[:i:i], ms[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("%w: %s for %s", store.ErrNotHeld, id, f)
}

type WatcherInfo struct {
	mu   sync.Mutex
	info *store.WatcherInfo
}

func NewWatcherInfo() *WatcherInfo { return &WatcherInfo{} }

var _ store.WatcherInfoStore = (*WatcherInfo)(nil)

func (w *WatcherInfo) Put(_ context.Context, i store.WatcherInfo) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.info = &i
	return nil
}

func (w *WatcherInfo) Get(context.Context) (store.WatcherInfo, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.info == nil {
		return store.WatcherInfo{}, store.ErrNoWatcherInfo
	}
	return *w.info, nil
}
