// Package store holds the interfaces for mail, queue and watcher marks. Nothing
// outside an implementation knows paths or file formats.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

var (
	ErrUndeliverable = errors.New("undeliverable: the pane is closed")
	ErrNoEntry       = errors.New("no such queue entry")
	// ErrNotWaiting: the entry was no longer waiting when it was claimed, so
	// another typer has it.
	ErrNotWaiting = errors.New("queue entry is no longer waiting")
	// ErrUnreadablePane: a pane's files could not be read, so a walk over
	// every pane left it out.
	ErrUnreadablePane = errors.New("unreadable pane")
	// ErrConflict is for an Update function that finds the marks changed since
	// the caller decided.
	ErrConflict = errors.New("marks changed since they were read")
	// ErrOutboxFull is a Hold past the outbox's limit.
	ErrOutboxFull = errors.New("the outbox is full")
	ErrNotHeld    = errors.New("no such held mail")
	// ErrNoWatcherInfo: no watcher has recorded what it runs.
	ErrNoWatcherInfo = errors.New("no watcher status recorded")
)

// A pane is identified by Host and Pane. Session is carried so a ref can be
// handed back whole; it never selects a mailbox, queue or marks, and a store
// returns the session first recorded for the pane.

type Sender struct {
	Pane  backend.PaneRef
	Label string
	// HostID is the host id of the sender's machine, "" for this one and for
	// a machine known here by name alone. Pane.Host is still its name here.
	HostID string
	// Claimed is the name the sender's machine gave for itself, "" for this
	// one and for mail stored before it was kept.
	Claimed string
}

// Host is the sender's machine, "" for this one.
func (s Sender) Host() string {
	if s.Pane.Host == backend.LocalHost {
		return ""
	}
	return s.Pane.Host
}

type Message struct {
	ID      uint64
	From    Sender
	Subject string
	Body    string
	SentAt  time.Time
	ReadAt  time.Time // zero while unread
	// OriginID is the sending machine's id for mail from another machine,
	// "" for local mail.
	OriginID string
}

// Duplicate reports whether m is a resend of stored: the same OriginID from
// the same machine.
func (m Message) Duplicate(stored Message) bool {
	return m.OriginID != "" && stored.OriginID == m.OriginID && remote.SameSender(
		remote.SentBy{Host: stored.From.Pane.Host, Claimed: stored.From.Claimed, ID: stored.From.HostID},
		remote.SentBy{Host: m.From.Pane.Host, Claimed: m.From.Claimed, ID: m.From.HostID})
}

type MailStore interface {
	// Send fails with ErrUndeliverable if the mailbox was closed. A message
	// the mailbox already holds (Message.Duplicate) is not stored again: Send
	// returns the stored one's id, even once the mailbox is closed.
	Send(ctx context.Context, to backend.PaneRef, m Message) (id uint64, err error)
	Unread(ctx context.Context, pane backend.PaneRef) ([]Message, error)
	MarkRead(ctx context.Context, pane backend.PaneRef, ids []uint64, at time.Time) error
	// Close marks the pane gone: later sends are undeliverable.
	Close(ctx context.Context, pane backend.PaneRef, at time.Time) error
	Summary(ctx context.Context, pane backend.PaneRef) (core.MailSummary, error)
}

// PaneEntry is a queued entry with the pane it is queued for.
type PaneEntry struct {
	Pane  backend.PaneRef
	Entry core.Entry
}

// Outcome is how an entry left the queue.
type Outcome string

const (
	// Taken: the pane took the typed entry, or it was unstalled.
	Taken Outcome = "taken"
	// Removed: queue rm took it out.
	Removed Outcome = "removed"
)

// Finished is what is kept of an entry once it has left the queue.
type Finished struct {
	ID                    string
	Outcome               Outcome
	QueuedAt, TypedAt, At time.Time
}

// A QueueStore that keeps panes apart can find one unreadable. ListAll then
// returns the other panes' entries with ErrUnreadablePane, and a lookup by an
// id that none of them holds fails with it, not ErrNoEntry.
type QueueStore interface {
	// Add enforces the queue limits and assigns the entry's id.
	Add(ctx context.Context, pane backend.PaneRef, e core.Entry) (core.Entry, error)
	// AddFirst is Add with the entry put at the head of the pane's queue,
	// ahead of every entry there, whatever its state.
	AddFirst(ctx context.Context, pane backend.PaneRef, e core.Entry) (core.Entry, error)
	// List returns the pane's entries in queue order.
	List(ctx context.Context, pane backend.PaneRef) ([]core.Entry, error)
	// Remove returns the entry and the pane it was queued for, and records
	// how it left the queue at at: the newest Rules.QueueEntries finished
	// records are kept per pane.
	Remove(ctx context.Context, id string, how Outcome, at time.Time) (backend.PaneRef, core.Entry, error)
	// Find returns the entry while it is queued, or its finished record once
	// it has left the queue; ErrNoEntry when the store knows neither.
	Find(ctx context.Context, id string) (backend.PaneRef, core.Entry, *Finished, error)
	// Finished is the pane's finished records, oldest first.
	Finished(ctx context.Context, pane backend.PaneRef) ([]Finished, error)
	// ListAll is every pane's entries with their pane: panes in order of host
	// then pane id (byte order), each pane's entries in queue order.
	ListAll(ctx context.Context) ([]PaneEntry, error)
	Update(ctx context.Context, e core.Entry) error
	// Claim stores e (the entry moved to delivering) only if the stored entry
	// is still waiting, in one step under the pane's lock, so two typers can
	// never both win. A stored entry in any other state gives ErrNotWaiting.
	Claim(ctx context.Context, e core.Entry) error
	// Drop forgets the pane's entries and finished records.
	Drop(ctx context.Context, pane backend.PaneRef) error
}

type MarkStore interface {
	Get(ctx context.Context, pane backend.PaneRef) (core.Marks, error)
	// Update is a read-modify-write in one locked call: fn gets the stored
	// marks and returns the ones to store. An error from fn stores nothing and
	// is returned as it is.
	Update(ctx context.Context, pane backend.PaneRef, fn func(core.Marks) (core.Marks, error)) error
	Drop(ctx context.Context, pane backend.PaneRef) error
}

// Changes tells the watcher that a CLI call wrote to a pane's mail or queue.
type Changes interface {
	Changes(ctx context.Context) <-chan backend.PaneRef
}

// HeldMail is a message for another machine that could not be delivered yet.
type HeldMail struct {
	// ID is the message id made once by the sender: every retry carries it,
	// so the other machine stores the message once.
	ID string
	// For is the file the message is held in.
	For HeldFor
	// Host is the destination machine as addressed, which it is shown and
	// named by; Target the pane there, as addressed.
	Host, Target string
	// From is the sender; its MessageID is unused, ID is the message's.
	From            remote.Origin
	Subject, Body   string
	HeldAt, LastTry time.Time
	Attempts        int
	// Unknown is set once any attempt's outcome was unknown: the message may
	// have been delivered.
	Unknown   bool
	LastError string
	// Stall is a stall mail: no pane sent it, so nobody is told if it is
	// given up.
	Stall bool
	// GaveUp is the audit action of a message given up whose notice to its
	// sender has not been sent yet; it is not called for again.
	GaveUp string
}

type Outbox interface {
	// Hold appends m behind the mail already held in m.For. It fails with
	// ErrOutboxFull when Rules.OutboxMessages are held across all files.
	Hold(ctx context.Context, m HeldMail) error
	// Held is every held message by file, each file's oldest first.
	Held(ctx context.Context) (map[HeldFor][]HeldMail, error)
	// Update replaces the held message with m's For and ID; ErrNotHeld if
	// there is none.
	Update(ctx context.Context, m HeldMail) error
	Remove(ctx context.Context, f HeldFor, id string) error
}

// WatcherInfo is what the running watcher recorded about itself when it
// started.
type WatcherInfo struct {
	Version    string
	PID        int
	ConfigFile string // "" when no config file was loaded
	HostName   string
}

// WatcherInfoStore holds the WatcherInfo of the last watcher that started.
type WatcherInfoStore interface {
	// Put replaces the recorded info.
	Put(ctx context.Context, w WatcherInfo) error
	// Get fails with ErrNoWatcherInfo when nothing was recorded.
	Get(ctx context.Context) (WatcherInfo, error)
}
