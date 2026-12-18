package core

import "time"

type Verdict int

const (
	GatePending Verdict = iota
	GateTaken
	GateStalled
)

// Gate decides whether text typed at e.TypedAt was taken by the agent: the
// pane changed state at or after the typing and is now in a working,
// never-type or turn-end state.
func Gate(e Entry, v PaneView, r Rules, now time.Time) Verdict {
	s := v.Status
	st := s.Effective()
	switch {
	case v.Generic:
		// A generic program need not go working; any newer record is a sign.
		if !s.UpdatedAt.Before(e.TypedAt) && s.OwnerMatches {
			return GateTaken
		}
	case s.ChangedSince(e.TypedAt) && (has(r.WorkingStates, st) || has(r.NeverTypeStates, st) || has(r.TurnEndStates, st)):
		return GateTaken
	}
	if now.Sub(e.TypedAt) >= r.StallWindow {
		return GateStalled
	}
	return GatePending
}
