// Package rex is the Backend for the Rex multiplexer. It drives the rex CLI
// and nothing outside this package knows the CLI exists.
package rex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

const host = backend.LocalHost

// Locker serialises work across processes, so two first starts cannot each
// create the agents tab.
type Locker interface {
	Lock(ctx context.Context, name string) (unlock func(), err error)
}

// Tabs remembers the id of the tab last used for a label, so a renamed tab is
// found again. Tab returns "" for one it does not know. It is a hint: a failure
// goes to Options.OnError and counts as not known.
type Tabs interface {
	Tab(ctx context.Context, session, label string) (id string, err error)
	SetTab(ctx context.Context, session, label, id string) error
}

// NoTabs remembers no tab, for another machine's server, whose tabs this
// machine does not keep.
type NoTabs struct{}

func (NoTabs) Tab(context.Context, string, string) (string, error)  { return "", nil }
func (NoTabs) SetTab(context.Context, string, string, string) error { return nil }

// Options are the values the backend takes from config.
type Options struct {
	// Split is layout.split.
	Split string
	// Urgent are the states that outrank a newer record: states.never_type.
	Urgent []string
	// EventBuffer and EventLineBytes are rex.event_buffer and
	// rex.event_line_bytes.
	EventBuffer, EventLineBytes int
	Locker                      Locker
	Tabs                        Tabs
	// OnError receives errors that stop nothing.
	OnError func(error)
}

type Backend struct {
	run    Runner
	opt    Options
	getenv func(string) string
	// server is the other machine's server every call goes to; empty for this machine's.
	server string

	mu   sync.Mutex
	self *backend.PaneRef
}

// New builds the backend. getenv reads $REX_BLOCK.
func New(r Runner, opt Options, getenv func(string) string) *Backend {
	return &Backend{run: r, opt: opt, getenv: getenv}
}

var _ backend.Backend = (*Backend)(nil)

func (b *Backend) call(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	out, err := b.run.Run(ctx, stdin, args...)
	return out, wrapNotFound(err)
}

func (b *Backend) json(ctx context.Context, v any, args ...string) error {
	out, err := b.call(ctx, "", args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("rex %s: unreadable output: %w", strings.Join(args, " "), err)
	}
	return nil
}

func (b *Backend) Self(ctx context.Context) (backend.PaneRef, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.self != nil {
		return *b.self, true, nil
	}
	if b.getenv("REX_BLOCK") == "" {
		return backend.PaneRef{}, false, nil
	}
	var who struct {
		Session string `json:"session_id"`
		Block   string `json:"block_id"`
	}
	if err := b.json(ctx, &who, "whoami", "--json"); err != nil {
		return backend.PaneRef{}, false, err
	}
	if who.Block == "" || who.Session == "" {
		return backend.PaneRef{}, false, nil
	}
	ref := backend.PaneRef{Host: host, Session: who.Session, Pane: who.Block}
	b.self = &ref
	return ref, true, nil
}

type window struct {
	ID      string `json:"window_id"`
	Label   string `json:"label"`
	Focused string `json:"focused_block_id"`
	Layers  []struct {
		Blocks []struct {
			ID    string `json:"block_id"`
			Label string `json:"label"`
		} `json:"blocks"`
	} `json:"layers"`
}

type view struct {
	Session string   `json:"session_id"`
	Windows []window `json:"windows"`
}

// findTab is the first window with the label, or else the one remembered for
// it, which was renamed. Every caller picks the tab this way, so they agree
// when there is more than one. The caller holds the tab lock.
func (b *Backend) findTab(ctx context.Context, v view, label string) (window, bool) {
	known, err := b.opt.Tabs.Tab(ctx, v.Session, label)
	if err != nil {
		b.opt.OnError(fmt.Errorf("reading the remembered %q tab (move the file aside): %w", label, err))
	}
	for _, w := range v.Windows {
		if w.Label == label {
			if err == nil && w.ID != known {
				b.rememberTab(ctx, v, label, w.ID)
			}
			return w, true
		}
	}
	for _, w := range v.Windows {
		if known != "" && w.ID == known {
			return w, true
		}
	}
	return window{}, false
}

func (b *Backend) rememberTab(ctx context.Context, v view, label, id string) {
	if id == "" {
		return
	}
	if err := b.opt.Tabs.SetTab(ctx, v.Session, label, id); err != nil {
		b.opt.OnError(fmt.Errorf("remembering the %q tab: %w", label, err))
	}
}

// lastBlock is the pane a new one splits beside.
func (w window) lastBlock() string {
	id := ""
	for _, l := range w.Layers {
		for _, bl := range l.Blocks {
			id = bl.ID
		}
	}
	return id
}

// lockTab serialises tab creation for one session and label.
func (b *Backend) lockTab(ctx context.Context, session, label string) (func(), error) {
	return b.opt.Locker.Lock(ctx, "tab-"+session+"-"+label)
}

func (b *Backend) view(ctx context.Context, session string) (view, error) {
	var v view
	err := b.json(ctx, &v, "window", "ls", "--json", "-s", session)
	return v, err
}

func (b *Backend) Sessions(ctx context.Context) ([]backend.Session, error) {
	var r struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err := b.json(ctx, &r, "session", "ls", "--json"); err != nil {
		return nil, err
	}
	out := make([]backend.Session, len(r.Sessions))
	for i, s := range r.Sessions {
		out[i] = backend.Session{ID: s.ID, Label: s.Label}
	}
	return out, nil
}

func (b *Backend) ListPanes(ctx context.Context) ([]backend.PaneInfo, error) {
	sessions, err := b.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	var out []backend.PaneInfo
	for _, s := range sessions {
		v, err := b.view(ctx, s.ID)
		if errors.Is(err, backend.ErrNoPane) {
			continue // the session closed while we listed
		}
		if err != nil {
			return nil, err
		}
		for _, w := range v.Windows {
			for _, l := range w.Layers {
				for _, bl := range l.Blocks {
					out = append(out, backend.PaneInfo{
						Ref:   backend.PaneRef{Host: host, Session: s.ID, Pane: bl.ID},
						Label: bl.Label, TabLabel: w.Label,
					})
				}
			}
		}
	}
	return out, nil
}

func (b *Backend) Resolve(ctx context.Context, q string) (backend.PaneRef, error) {
	panes, err := b.ListPanes(ctx)
	if err != nil {
		return backend.PaneRef{}, err
	}
	return backend.Match(panes, q)
}

// checkLabel refuses a label rex would read as a flag.
func checkLabel(what, label string) error {
	if strings.HasPrefix(label, "-") {
		return fmt.Errorf("%s %q must not start with '-'", what, label)
	}
	return nil
}

func spawnFlags(spec backend.PaneSpec) []string {
	var f []string
	if spec.Cwd != "" {
		f = append(f, "--cwd", spec.Cwd)
	}
	for _, k := range slices.Sorted(maps.Keys(spec.Env)) {
		f = append(f, "--env", k+"="+spec.Env[k])
	}
	return f
}

// CreatePane starts spec.Argv in the tab findTab picks for spec.TabLabel, splitting
// beside the tab's last pane. A missing tab is created holding the command
// itself, so no empty shell is left behind. The lookup and the creation run
// under the tab lock, so two first starts make one tab.
func (b *Backend) CreatePane(ctx context.Context, spec backend.PaneSpec) (backend.PaneRef, error) {
	if err := checkLabel("pane label", spec.Label); err != nil {
		return backend.PaneRef{}, err
	}
	if err := checkLabel("tab label", spec.TabLabel); err != nil {
		return backend.PaneRef{}, err
	}
	unlock, err := b.lockTab(ctx, spec.Session, spec.TabLabel)
	if err != nil {
		return backend.PaneRef{}, err
	}
	defer unlock()
	v, err := b.view(ctx, spec.Session)
	if err != nil {
		return backend.PaneRef{}, err
	}
	anchor := ""
	if w, ok := b.findTab(ctx, v, spec.TabLabel); ok {
		anchor = w.lastBlock()
	}
	var made struct {
		Window string   `json:"window_id"`
		Blocks []string `json:"block_ids"`
	}
	focus := fmt.Sprintf("--focus=%t", spec.Focus)
	if anchor == "" {
		args := append([]string{"window", "new", spec.TabLabel, "-s", spec.Session, focus, "--json"}, spawnFlags(spec)...)
		err = b.json(ctx, &made, append(args, append([]string{"--"}, spec.Argv...)...)...)
	} else {
		args := append([]string{"run", "-s", spec.Session, "-b", anchor, "--split", b.opt.Split, focus, "--label", spec.Label, "--json"}, spawnFlags(spec)...)
		err = b.json(ctx, &made, append(args, append([]string{"--"}, spec.Argv...)...)...)
	}
	if err != nil {
		return backend.PaneRef{}, err
	}
	if len(made.Blocks) == 0 {
		return backend.PaneRef{}, fmt.Errorf("rex created no block")
	}
	ref := backend.PaneRef{Host: host, Session: spec.Session, Pane: made.Blocks[0]}
	if anchor == "" && spec.Label != "" {
		if _, err := b.call(ctx, "", "block", "rename", "-s", spec.Session, ref.Pane, spec.Label); err != nil {
			// An unlabelled pane cannot be found again, so do not leave it.
			return backend.PaneRef{}, errors.Join(err, b.ClosePane(ctx, ref))
		}
	}
	if anchor == "" {
		b.rememberTab(ctx, v, spec.TabLabel, made.Window)
	}
	return ref, nil
}

func (b *Backend) ClosePane(ctx context.Context, p backend.PaneRef) error {
	_, err := b.call(ctx, "", "block", "close", "-s", p.Session, p.Pane)
	return err
}

func (b *Backend) SendText(ctx context.Context, p backend.PaneRef, text string) error {
	_, err := b.call(ctx, text, "send", "-s", p.Session, "-b", p.Pane)
	return err
}

func (b *Backend) SendKey(ctx context.Context, p backend.PaneRef, keys ...string) error {
	_, err := b.call(ctx, "", append([]string{"send-key", "-s", p.Session, "-b", p.Pane}, keys...)...)
	return err
}

func (b *Backend) rows(ctx context.Context, p backend.PaneRef) (int, error) {
	var sz struct {
		Rows int `json:"rows"`
	}
	if err := b.json(ctx, &sz, "block", "call", "-s", p.Session, "-b", p.Pane, "size", "{}"); err != nil {
		return 0, err
	}
	return sz.Rows, nil
}

// Capture is the last rows of the capture: rex prints the scrollback too, and
// text that scrolled off is no longer what the pane shows.
func (b *Backend) Capture(ctx context.Context, p backend.PaneRef) (backend.Screen, error) {
	rows, err := b.rows(ctx, p)
	if err != nil {
		return backend.Screen{}, err
	}
	out, err := b.call(ctx, "", "capture", "-s", p.Session, "-b", p.Pane, "--format=vt")
	if err != nil {
		return backend.Screen{}, err
	}
	return ParseVT(string(out)).Tail(rows), nil
}

func (b *Backend) Scrollback(ctx context.Context, p backend.PaneRef) (backend.Screen, error) {
	out, err := b.call(ctx, "", "capture", "-s", p.Session, "-b", p.Pane, "--format=vt", "--trim")
	if err != nil {
		return backend.Screen{}, err
	}
	return ParseVT(string(out)), nil
}

type record struct {
	ID        string    `json:"id"`
	State     string    `json:"state"`
	Kind      string    `json:"kind"`
	App       string    `json:"app"`
	Effective string    `json:"effective_app"`
	Msg       string    `json:"msg"`
	UpdatedAt time.Time `json:"updated_at"`
	Owner     *struct {
		PID  int    `json:"pid"`
		Name string `json:"name"`
	} `json:"owner"`
}

func (r record) status() *backend.StatusRecord {
	s := &backend.StatusRecord{ID: r.ID, State: r.State, Kind: r.Kind, App: r.Effective, Msg: r.Msg, UpdatedAt: r.UpdatedAt}
	if s.App == "" {
		s.App = r.App
	}
	if r.Owner != nil {
		s.OwnerPID, s.OwnerName = r.Owner.PID, r.Owner.Name
	}
	return s
}

// Status is the record that matters most. A program may report under child
// ids (Codex's startup/trust), so there can be several; one in an urgent state
// (blocked, error) wins over a newer one that is not, since typing into a
// blocked pane is the harm to avoid. Otherwise the newest.
func (b *Backend) Status(ctx context.Context, p backend.PaneRef) (*backend.StatusRecord, error) {
	var r struct {
		Records []record `json:"records"`
	}
	if err := b.json(ctx, &r, "block", "call", "-s", p.Session, "-b", p.Pane, "program_status", "{}"); err != nil {
		return nil, err
	}
	return b.pick(r.Records), nil
}

func (b *Backend) pick(records []record) *backend.StatusRecord {
	if len(records) == 0 {
		return nil
	}
	urgent := func(x record) bool {
		for _, s := range b.opt.Urgent {
			if x.State == s {
				return true
			}
		}
		return false
	}
	pick := records[0]
	for _, x := range records[1:] {
		switch {
		case urgent(x) && !urgent(pick):
			pick = x
		case urgent(x) == urgent(pick) && x.UpdatedAt.After(pick.UpdatedAt):
			pick = x
		}
	}
	return pick.status()
}

func (b *Backend) Foreground(ctx context.Context, p backend.PaneRef) (int, string, error) {
	var r struct {
		Foreground *struct {
			PID  int    `json:"pid"`
			Name string `json:"name"`
		} `json:"foreground"`
	}
	if err := b.json(ctx, &r, "block", "call", "-s", p.Session, "-b", p.Pane, "process", "{}"); err != nil {
		return 0, "", err
	}
	if r.Foreground == nil {
		return 0, "", nil
	}
	return r.Foreground.PID, r.Foreground.Name, nil
}

func (b *Backend) Focus(ctx context.Context, p backend.PaneRef) error {
	_, err := b.call(ctx, "", "block", "focus", "-s", p.Session, p.Pane)
	return err
}

func (b *Backend) Ping(ctx context.Context) error {
	_, err := b.call(ctx, "", "whoami", "--json")
	return err
}

type wireEvent struct {
	Type    string `json:"type"`
	Payload struct {
		Session string `json:"session_id"`
		Event   struct {
			Type    string `json:"type"`
			Payload struct {
				Block string          `json:"block_id"`
				Name  string          `json:"name"`
				Inner json.RawMessage `json:"payload"`
			} `json:"payload"`
		} `json:"event"`
	} `json:"payload"`
}

// decodeEvent maps one line of `rex events --all --json`. Lines that are not
// about a block's status, process or closing give ok=false.
func decodeEvent(line []byte) (backend.Event, bool) {
	var w wireEvent
	if json.Unmarshal(line, &w) != nil || w.Type != "session_event" {
		return backend.Event{}, false
	}
	e := w.Payload.Event
	ref := backend.PaneRef{Host: host, Session: w.Payload.Session, Pane: e.Payload.Block}
	switch {
	case e.Type == "block_closed":
		return backend.Event{Kind: backend.PaneClosed, Pane: ref}, true
	case e.Type == "block_event" && e.Payload.Name == "program_status_changed":
		ev := backend.Event{Kind: backend.StatusChanged, Pane: ref}
		if rec := e.Payload.Inner; len(rec) > 0 {
			var in struct {
				Record *record `json:"record"`
			}
			if json.Unmarshal(rec, &in) == nil && in.Record != nil {
				ev.Status = in.Record.status()
			}
		}
		return ev, true
	case e.Type == "block_event" && e.Payload.Name == "process_changed":
		return backend.Event{Kind: backend.ProcessChanged, Pane: ref}, true
	}
	return backend.Event{}, false
}

// Events streams every event on the server. The channel gets a Disconnected
// event, carrying why, and closes when the stream ends or ctx is cancelled.
func (b *Backend) Events(ctx context.Context) (<-chan backend.Event, error) {
	rc, err := b.run.Stream(ctx, "events", "--all", "--json")
	if err != nil {
		return nil, err
	}
	ch := make(chan backend.Event, b.opt.EventBuffer)
	go func() {
		defer close(ch)
		defer rc.Close()
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 0, min(64*1024, b.opt.EventLineBytes)), b.opt.EventLineBytes)
		for sc.Scan() {
			if ev, ok := decodeEvent(sc.Bytes()); ok {
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
		why := sc.Err()
		if why == nil {
			why = rc.Err()
		}
		if why == nil {
			why = errors.New("the event stream ended")
		}
		select {
		case ch <- backend.Event{Kind: backend.Disconnected, Err: why}:
		case <-ctx.Done():
		}
	}()
	return ch, nil
}
