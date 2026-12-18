// Package backend is the terminal multiplexer interface.
package backend

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ErrNoPane means the pane (or its session) no longer exists.
var ErrNoPane = errors.New("no such pane")

// ShortID is the last 8 characters of a pane id: what `rex-agents list` shows
// and what a queue entry's By holds for an unlabelled pane.
func ShortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}

// LabelOf is p's label in panes, or its short id when it has none; found is
// false when p is not in panes.
func LabelOf(panes []PaneInfo, p PaneRef) (label string, found bool) {
	for _, info := range panes {
		if info.Ref.Key() == p.Key() {
			label, found = info.Label, true
			break
		}
	}
	if label == "" {
		label = ShortID(p.Pane)
	}
	return label, found
}

// KeyEnter submits what was typed. SendKey takes Rex key syntax.
const KeyEnter = "enter"

// PaneRef names a pane. Host is LocalHost for this machine's panes; only a
// mail sender on another machine carries that machine's name.
type PaneRef struct{ Host, Session, Pane string }

// PaneKey is a pane's identity: Host and Pane. The session rides along in a
// PaneRef but never selects a pane.
type PaneKey struct{ Host, Pane string }

func (p PaneRef) Key() PaneKey { return PaneKey{p.Host, p.Pane} }

const LocalHost = "local"

// IsLocalHost reports whether name is LocalHost, ignoring case as host names do.
func IsLocalHost(name string) bool { return strings.EqualFold(name, LocalHost) }

type PaneSpec struct {
	Session, TabLabel, Label, Cwd string
	Argv                          []string
	Env                           map[string]string
	Focus                         bool // always false from start-agent
}

// Session is a Rex session: its id and the label people call it by.
type Session struct{ ID, Label string }

type PaneInfo struct {
	Ref      PaneRef
	Label    string
	TabLabel string
}

// PaneSnapshot is what one read of a server found about a pane. Status is nil
// when the pane has no record, and Screen is read only for a pane whose status
// is urgent (states.never_type), after which Status is read again.
type PaneSnapshot struct {
	PaneInfo
	TabID, SessionLabel string
	// Title is the title the pane's program set.
	Title  string
	Status *StatusRecord
	Screen Screen
	// FgPID, FgName and Cwd are the pane's foreground process.
	FgPID       int
	FgName, Cwd string
}

// ServerID is how a server names itself and its machine. Host is the machine
// and account it runs as, kept in a file of its state directory, so it holds
// across restarts; two machines can share one after a disk copy, and a server
// with no state directory gives none. Instance changes at every restart, which
// tells apart two servers that share a Host.
type ServerID struct{ Host, Instance string }

// Snapshot is one read of a server: its own ids and the panes it found.
type Snapshot struct {
	Server ServerID
	Panes  []PaneSnapshot
}

// Servers reaches another machine's multiplexer.
type Servers interface {
	// Server is the backend for server, a host's label or address. Its Self
	// is never a pane.
	Server(server string) Backend
}

// MenuFile writes the menus the multiplexer loads.
type MenuFile interface {
	// Install writes the menus, to run program with env and to find rexBinary,
	// and returns the file written.
	Install(ctx context.Context, program, rexBinary string, env map[string]string) (path string, err error)
}

// StatusRecord is the pane's OSC 7501 Program Status.
type StatusRecord struct {
	// ID is the record's child id (Codex's startup/trust); empty for the
	// program's own record.
	ID                    string
	State, Kind, App, Msg string
	UpdatedAt             time.Time
	OwnerPID              int
	OwnerName             string
}

// OwnedBy reports whether the record was set by the pane's foreground process
// pid. A record with no owner always matches; one whose owner is gone is stale.
func (r StatusRecord) OwnedBy(pid int) bool { return r.OwnerPID == 0 || r.OwnerPID == pid }

type Cell struct {
	Rune rune
	Dim  bool
	// Fg is the foreground colour as "r,g,b" (24-bit) or the palette number
	// (256-colour); empty for the default colour.
	Fg string
}

type Line []Cell

func (l Line) String() string {
	var b strings.Builder
	for _, c := range l {
		b.WriteRune(c.Rune)
	}
	return b.String()
}

// Pick is the runes of the cells f selects.
func (l Line) Pick(f func(Cell) bool) string {
	var b strings.Builder
	for _, c := range l {
		if f(c) {
			b.WriteRune(c.Rune)
		}
	}
	return b.String()
}

// Split separates the cells drawn plain from those drawn dim.
func (l Line) Split() (plain, dim string) {
	return l.Pick(func(c Cell) bool { return !c.Dim }), l.Pick(func(c Cell) bool { return c.Dim })
}

// Screen is the pane's current screen, parsed from VT output.
type Screen struct{ Lines []Line }

func (s Screen) Text() string {
	out := make([]string, len(s.Lines))
	for i, l := range s.Lines {
		out[i] = l.String()
	}
	return strings.Join(out, "\n")
}

// Tail is the last n lines.
func (s Screen) Tail(n int) Screen {
	if n >= len(s.Lines) || n <= 0 {
		return s
	}
	return Screen{Lines: s.Lines[len(s.Lines)-n:]}
}

type EventKind int

const (
	StatusChanged EventKind = iota
	PaneClosed
	ProcessChanged
	Disconnected
)

type Event struct {
	Kind   EventKind
	Pane   PaneRef
	Status *StatusRecord
	// Err says why a Disconnected event happened.
	Err error
}

type Backend interface {
	// Self is the caller's own pane, from $REX_BLOCK resolved to its session.
	// ok is false with a nil error when the caller is not in a pane; an
	// error means the server could not be asked.
	Self(ctx context.Context) (self PaneRef, ok bool, err error)
	// Resolve takes a full id, an id suffix, or a pane label.
	Resolve(ctx context.Context, query string) (PaneRef, error)
	CreatePane(ctx context.Context, spec PaneSpec) (PaneRef, error)
	ListPanes(ctx context.Context) ([]PaneInfo, error)
	Sessions(ctx context.Context) ([]Session, error)
	ClosePane(ctx context.Context, p PaneRef) error
	SendText(ctx context.Context, p PaneRef, text string) error
	// SendKey sends the keys in one call, in order.
	SendKey(ctx context.Context, p PaneRef, keys ...string) error
	// Capture is the rows the pane shows now, not its scrollback.
	Capture(ctx context.Context, p PaneRef) (Screen, error)
	// Scrollback is the scrollback followed by the visible rows.
	Scrollback(ctx context.Context, p PaneRef) (Screen, error)
	// Status returns nil when the pane has no record. Of several records, it
	// is the newest in a states.never_type state, else the newest.
	Status(ctx context.Context, p PaneRef) (*StatusRecord, error)
	Foreground(ctx context.Context, p PaneRef) (pid int, name string, err error)
	// Snapshot reads every pane that reports a status in one call, or with a
	// full pane id that one pane whatever it reports. An id that is gone is
	// ErrNoPane.
	Snapshot(ctx context.Context, pane string) (Snapshot, error)
	// Focus makes p the focused pane of its session.
	Focus(ctx context.Context, p PaneRef) error
	// Show asks the app of the person at this machine to show tab tabID of
	// p's session, waiting up to wait for its answer.
	Show(ctx context.Context, p PaneRef, tabID string, wait time.Duration) error
	// Events closes its channel on disconnect.
	Events(ctx context.Context) (<-chan Event, error)
	Ping(ctx context.Context) error
}
