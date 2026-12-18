package core

import (
	"errors"
	"fmt"
	"time"
)

type EntryState string

const (
	EntryWaiting    EntryState = "waiting"
	EntryDelivering EntryState = "delivering"
	EntryStalled    EntryState = "stalled"
)

type Entry struct {
	ID   string
	Text string
	// By is who queued it: a label, or label@host for a pane on another
	// machine, host being this machine's name for it when it was queued.
	// ByHostID is that machine's host id, "" when it was known by name alone.
	By, ByHostID string
	QueuedAt     time.Time
	State        EntryState
	TypedAt      time.Time
}

var (
	ErrEmptyEntry    = errors.New("queue entry is empty")
	ErrQueueFull     = errors.New("queue is full")
	ErrEntryTooLarge = errors.New("queue entry is too large")
)

// ValidateAdd checks a new entry against the limits, given the current queue.
func ValidateAdd(q []Entry, text string, r Rules) error {
	switch {
	case text == "":
		return ErrEmptyEntry
	case len(q) >= r.QueueEntries:
		return fmt.Errorf("%w: %d entries already queued, limit %d", ErrQueueFull, len(q), r.QueueEntries)
	case len(text) > r.QueueEntryBytes:
		return fmt.Errorf("%w: %d bytes, limit %d", ErrEntryTooLarge, len(text), r.QueueEntryBytes)
	}
	return nil
}

// Head is the only entry that may be typed. Queue order is the slice order.
func Head(q []Entry) (Entry, bool) {
	if len(q) == 0 {
		return Entry{}, false
	}
	return q[0], true
}

// MarkTyped is the entry after its text was typed at now.
func (e Entry) MarkTyped(now time.Time) Entry {
	e.State, e.TypedAt = EntryDelivering, now
	return e
}

// RecoverDelivering is for a watcher restart: an entry caught mid-delivery may
// or may not have been typed, so it becomes stalled and is never typed again.
func RecoverDelivering(e Entry) Entry {
	if e.State == EntryDelivering {
		e.State = EntryStalled
	}
	return e
}
