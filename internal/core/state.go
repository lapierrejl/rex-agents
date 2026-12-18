// Package core holds the mail, queue and wake rules as plain logic: no I/O,
// no goroutines, and no clock of its own. Callers pass the time in.
package core

import "time"

type State string

// Unknown is the state of a pane with no record or a stale one. It is never
// typable, whatever the config says.
const Unknown State = "unknown"

// Rules is everything the decisions depend on, built from config by the caller.
type Rules struct {
	Rest, MailGrace, WakeGap, StallWindow time.Duration

	QueueEntries, QueueEntryBytes, MailBodyBytes, MailSubjectBytes int
	WakeMaxSenders, WakeNameLen                                    int
	// OutboxMessages is how many messages the outbox holds across all hosts.
	OutboxMessages int

	RestStates, WorkingStates, TurnEndStates, NeverTypeStates []State
	// TurnEndAs is the state a pane counts as when its harness's turn hook
	// says the turn ended while Rex still reports a working state.
	TurnEndAs State

	TypeIntoGeneric bool
	// ReadCommand is the command the wake line tells the agent to run.
	ReadCommand string
}

func has(set []State, s State) bool {
	for _, x := range set {
		if x == s {
			return true
		}
	}
	return false
}

// IsNeverType reports whether s is a state nothing may be typed in.
func (r Rules) IsNeverType(s State) bool { return has(r.NeverTypeStates, s) }

// IsWorking reports whether s is a state of an agent in a turn.
func (r Rules) IsWorking(s State) bool { return has(r.WorkingStates, s) }

// Typable reports whether text may be typed into a pane in state s.
func (r Rules) Typable(s State) bool {
	if s == Unknown || s == "" || has(r.NeverTypeStates, s) {
		return false
	}
	return has(r.RestStates, s)
}

// Snapshot is the latest status of a pane.
type Snapshot struct {
	State State
	Kind  string
	// Since is when the pane entered State; UpdatedAt is when its record last
	// changed, which also moves when a record repeats the same state.
	Since, UpdatedAt time.Time
	// ChangedAt is the newest UpdatedAt of a record seen to differ in state
	// from the record before it, in Status reads or in status events. It only
	// rises, so a late record from before a newer change lowers nothing.
	ChangedAt time.Time
	// OwnerMatches is false when the process that set the record is no longer
	// the pane's foreground process.
	OwnerMatches bool
}

// Effective is the state to act on: a record whose owner is gone is stale.
func (s Snapshot) Effective() State {
	if !s.OwnerMatches || s.State == "" {
		return Unknown
	}
	return s.State
}

// ChangedSince reports whether the pane was seen to change state at or after t.
func (s Snapshot) ChangedSince(t time.Time) bool { return !s.ChangedAt.Before(t) }

// MovedAt is when the pane's rest starts, by either Since or ChangedAt: a turn
// seen only in events leaves Since where it was until the next read.
func (s Snapshot) MovedAt() time.Time { return Later(s.Since, s.ChangedAt) }

// TurnEnded reports whether the harness's hooks say the turn is over.
func (m Marks) TurnEnded() bool { return m.TurnEndedAt.After(m.TurnStartedAt) }

// WithTurnHooks is s corrected by the turn hooks, for a pane whose harness
// keeps reporting working after its turn ends (a background shell still
// runs). Only a working record is reinterpreted: blocked, error and unknown
// stay as they are.
func (r Rules) WithTurnHooks(s Snapshot, m Marks) Snapshot {
	if !s.OwnerMatches || !has(r.WorkingStates, s.State) {
		return s
	}
	if m.TurnEnded() && r.TurnEndAs != "" {
		s.State, s.Since, s.ChangedAt = r.TurnEndAs, m.TurnEndedAt, m.TurnEndedAt
		return s
	}
	s.Since = Later(s.Since, m.TurnStartedAt)
	s.ChangedAt = Later(s.ChangedAt, m.TurnStartedAt)
	return s
}
