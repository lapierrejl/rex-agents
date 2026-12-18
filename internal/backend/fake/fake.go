// Package fake is an in-memory backend for tests.
package fake

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

var ErrNoPane = backend.ErrNoPane

func (f *Fake) SetTitle(p backend.PaneRef, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pn := f.panes[p]; pn != nil {
		pn.title = title
	}
}

type pane struct {
	title  string
	info   backend.PaneInfo
	status *backend.StatusRecord
	fgPID  int
	fgName string
	screen backend.Screen
	// The rest of what a snapshot reports.
	tabID, sessionLabel, cwd string
}

// Sent is one SendText call.
type Sent struct {
	Pane backend.PaneRef
	Text string
}

// Key is one key of a SendKey call.
type Key struct {
	Pane backend.PaneRef
	Key  string
}

type Fake struct {
	mu      sync.Mutex
	self    *backend.PaneRef
	selfErr error
	pingErr error
	panes   map[backend.PaneRef]*pane
	nextID  int
	events  chan backend.Event
	sent    []Sent
	keys    []Key
	focused []backend.PaneRef
	shown   []string
	showErr error
	server  backend.ServerID
	// sessions are the sessions AddSession made, in order.
	sessions []backend.Session
}

func New() *Fake {
	return &Fake{
		panes:  map[backend.PaneRef]*pane{},
		events: make(chan backend.Event, 64),
	}
}

func (f *Fake) get(p backend.PaneRef) (*pane, error) {
	if pn := f.panes[p]; pn != nil {
		return pn, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrNoPane, p.Pane)
}

// AddPane registers a pane with a foreground process of fgPID.
func (f *Fake) AddPane(ref backend.PaneRef, label string, fgPID int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.panes[ref] = &pane{info: backend.PaneInfo{Ref: ref, Label: label}, fgPID: fgPID}
}

func (f *Fake) SetSelf(p backend.PaneRef) { f.mu.Lock(); f.self = &p; f.mu.Unlock() }

func (f *Fake) SetStatus(p backend.PaneRef, rec *backend.StatusRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pn := f.panes[p]; pn != nil {
		pn.status = rec
	}
}

func (f *Fake) SetForeground(p backend.PaneRef, pid int, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pn := f.panes[p]; pn != nil {
		pn.fgPID, pn.fgName = pid, name
	}
}

func (f *Fake) SetScreen(p backend.PaneRef, s backend.Screen) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pn := f.panes[p]; pn != nil {
		pn.screen = s
	}
}

// SetPlace sets what a snapshot reports of where p is and what runs in it.
func (f *Fake) SetPlace(p backend.PaneRef, sessionLabel, tabID, tabLabel, cwd string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pn := f.panes[p]; pn != nil {
		pn.sessionLabel, pn.tabID, pn.info.TabLabel, pn.cwd = sessionLabel, tabID, tabLabel, cwd
	}
}

// Snapshot orders the panes by id.
func (f *Fake) Snapshot(_ context.Context, id string) (backend.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []backend.PaneSnapshot{}
	for ref, pn := range f.panes {
		if (id == "" && pn.status == nil) || (id != "" && ref.Pane != id) {
			continue
		}
		out = append(out, backend.PaneSnapshot{
			PaneInfo: pn.info, Title: pn.title, TabID: pn.tabID, SessionLabel: pn.sessionLabel,
			Status: pn.status, Screen: pn.screen, FgPID: pn.fgPID, FgName: pn.fgName, Cwd: pn.cwd,
		})
	}
	if id != "" && len(out) == 0 {
		return backend.Snapshot{}, fmt.Errorf("%w: %q", ErrNoPane, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref.Pane < out[j].Ref.Pane })
	return backend.Snapshot{Server: f.server, Panes: out}, nil
}

// SetServer sets the ids a snapshot reports for this server.
func (f *Fake) SetServer(id backend.ServerID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.server = id
}

// Focused is every Focus call, in order.
func (f *Fake) Focused() []backend.PaneRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]backend.PaneRef(nil), f.focused...)
}

func (f *Fake) Focus(_ context.Context, p backend.PaneRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.get(p); err != nil {
		return err
	}
	f.focused = append(f.focused, p)
	return nil
}

// SetShowError makes Show fail with err.
func (f *Fake) SetShowError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.showErr = err
}

// Shown is "session tab" for every Show that succeeded, in order.
func (f *Fake) Shown() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.shown...)
}

func (f *Fake) Show(_ context.Context, p backend.PaneRef, tabID string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.showErr != nil {
		return f.showErr
	}
	f.shown = append(f.shown, p.Session+" "+tabID)
	return nil
}

// Emit queues an event for Events subscribers.
func (f *Fake) Emit(e backend.Event) { f.events <- e }

// SentText is every SendText call so far, in order.
func (f *Fake) SentText() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Sent(nil), f.sent...)
}

func (f *Fake) Self(context.Context) (backend.PaneRef, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.selfErr != nil {
		return backend.PaneRef{}, false, f.selfErr
	}
	if f.self == nil {
		return backend.PaneRef{}, false, nil
	}
	return *f.self, true, nil
}

// SetSelfErr makes Self fail, as when the server is down.
func (f *Fake) SetSelfErr(err error) { f.mu.Lock(); f.selfErr = err; f.mu.Unlock() }

func (f *Fake) Resolve(_ context.Context, q string) (backend.PaneRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var hit []backend.PaneRef
	for ref, pn := range f.panes {
		if ref.Pane == q || pn.info.Label == q || strings.HasSuffix(ref.Pane, q) {
			hit = append(hit, ref)
		}
	}
	if len(hit) == 0 {
		return backend.PaneRef{}, fmt.Errorf("%w: %q", ErrNoPane, q)
	}
	if len(hit) != 1 {
		return backend.PaneRef{}, fmt.Errorf("%q matches %d panes", q, len(hit))
	}
	return hit[0], nil
}

func (f *Fake) CreatePane(_ context.Context, spec backend.PaneSpec) (backend.PaneRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	ref := backend.PaneRef{Host: "local", Session: spec.Session, Pane: fmt.Sprintf("pane%d", f.nextID)}
	f.panes[ref] = &pane{info: backend.PaneInfo{Ref: ref, Label: spec.Label, TabLabel: spec.TabLabel}}
	return ref, nil
}

// AddSession adds a session to the list Sessions gives.
func (f *Fake) AddSession(s backend.Session) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions = append(f.sessions, s)
}

func (f *Fake) Sessions(context.Context) ([]backend.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]backend.Session(nil), f.sessions...), nil
}

func (f *Fake) ListPanes(context.Context) ([]backend.PaneInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []backend.PaneInfo
	for _, pn := range f.panes {
		out = append(out, pn.info)
	}
	return out, nil
}

func (f *Fake) ClosePane(_ context.Context, p backend.PaneRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.get(p); err != nil {
		return err
	}
	delete(f.panes, p)
	return nil
}

func (f *Fake) SendText(_ context.Context, p backend.PaneRef, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.get(p); err != nil {
		return err
	}
	f.sent = append(f.sent, Sent{p, text})
	return nil
}

func (f *Fake) SendKey(_ context.Context, p backend.PaneRef, keys ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.get(p); err != nil {
		return err
	}
	for _, k := range keys {
		f.keys = append(f.keys, Key{p, k})
	}
	return nil
}

// SentKeys is every key sent, in order.
func (f *Fake) SentKeys() []Key {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Key(nil), f.keys...)
}

func (f *Fake) Capture(_ context.Context, p backend.PaneRef) (backend.Screen, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pn, err := f.get(p)
	if err != nil {
		return backend.Screen{}, err
	}
	return pn.screen, nil
}

func (f *Fake) Scrollback(c context.Context, p backend.PaneRef) (backend.Screen, error) {
	return f.Capture(c, p)
}

func (f *Fake) Status(_ context.Context, p backend.PaneRef) (*backend.StatusRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pn, err := f.get(p)
	if err != nil {
		return nil, err
	}
	return pn.status, nil
}

func (f *Fake) Foreground(_ context.Context, p backend.PaneRef) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pn, err := f.get(p)
	if err != nil {
		return 0, "", err
	}
	return pn.fgPID, pn.fgName, nil
}

func (f *Fake) Events(context.Context) (<-chan backend.Event, error) { return f.events, nil }

// SetPingErr makes Ping fail with err; nil makes it answer again.
func (f *Fake) SetPingErr(err error) { f.mu.Lock(); f.pingErr = err; f.mu.Unlock() }

func (f *Fake) Ping(context.Context) error { f.mu.Lock(); defer f.mu.Unlock(); return f.pingErr }

var _ backend.Backend = (*Fake)(nil)
