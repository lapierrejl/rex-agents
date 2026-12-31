package core

import "time"

type PaneView struct {
	Status Snapshot
	Queue  []Entry
	Mail   MailSummary
	Marks  Marks
	// Draft: the input box holds text someone typed (not a dim suggestion), or
	// the box its adapter should show was not found.
	Draft bool
	// Generic: the pane's program has no adapter.
	Generic bool
}

type TypingKind int

const (
	TypeEntry TypingKind = iota
	TypeWake
)

type Typing struct {
	Kind    TypingKind
	EntryID string // for TypeEntry
	Text    string
}

// Decision is what the caller should do now. At most one of Type, Stall,
// Unstall and Taken is set.
type Decision struct {
	Type *Typing
	// Stall: this delivering entry was not taken in time.
	Stall *string
	// Unstall: this stalled entry was taken late; remove it.
	Unstall *string
	// Taken: this delivering entry was taken; remove it.
	Taken *string
	// RecheckAt is when to decide again if nothing else changes; zero means
	// nothing is pending.
	RecheckAt time.Time
}

// Decide is the heart of the rules. It is pure: the caller rebuilds the view
// from its stores each time, so a restart loses nothing.
func Decide(v PaneView, r Rules, now time.Time) Decision {
	var d Decision
	st := v.Status.Effective()
	head, hasHead := Head(v.Queue)

	if hasHead {
		id := head.ID
		switch head.State {
		case EntryDelivering:
			switch Gate(head, v, r, now) {
			case GateTaken:
				d.Taken = &id
			case GateStalled:
				d.Stall = &id
			default:
				d.RecheckAt = head.TypedAt.Add(r.StallWindow)
			}
			return d
		case EntryStalled:
			// It may still sit in the input box, so nothing behind it is typed,
			// the wake included, until the entry is removed or the pane shows
			// the evidence the prompt gate accepts: a working state, or a
			// turn-end state, after a state change since the typing.
			if (has(r.WorkingStates, st) || has(r.TurnEndStates, st)) && v.Status.ChangedSince(head.TypedAt) {
				d.Unstall = &id
			}
			return d
		}
	}

	if v.Generic && !r.TypeIntoGeneric {
		return d
	}
	if !r.Typable(st) || v.Draft {
		return d
	}
	// A pane that has not changed state since the last typing has not acted on it,
	// unless the entry that stalled was removed since: that releases the queue.
	if !v.Status.ChangedAt.After(v.Marks.LastTypedAt) && !v.Marks.ReleasedAt.After(v.Marks.LastTypedAt) {
		return d
	}
	restAt := v.Status.MovedAt().Add(r.Rest)

	var due time.Time
	var typing Typing
	switch wakeAt, wake := WakeAt(v.Mail, v.Marks, r); {
	case hasHead:
		due = restAt
		typing = Typing{Kind: TypeEntry, EntryID: head.ID, Text: head.Text}
	case wake:
		due = Later(restAt, wakeAt)
		typing = Typing{Kind: TypeWake, Text: WakeLine(v.Mail, r)}
	default:
		return d
	}
	if now.Before(due) {
		d.RecheckAt = due
		return d
	}
	d.Type = &typing
	return d
}

// Later is the later of a and b.
func Later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
