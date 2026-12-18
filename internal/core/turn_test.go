package core_test

import (
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/coretest"
)

func TestWithTurnHooks(t *testing.T) {
	r := core.Rules{WorkingStates: []core.State{coretest.Working}, TurnEndAs: coretest.Done}
	ended := core.Marks{TurnEndedAt: at(10 * time.Second)}
	restarted := core.Marks{TurnEndedAt: at(10 * time.Second), TurnStartedAt: at(20 * time.Second)}
	// The kind changed at 30, after the next turn started at 20; the reads
	// last saw the state change at 5.
	kindChanged := core.Snapshot{State: coretest.Working, Since: at(30 * time.Second), ChangedAt: at(5 * time.Second), OwnerMatches: true}
	for name, tc := range map[string]struct {
		in          core.Snapshot
		m           core.Marks
		wantState   core.State
		wantSince   time.Duration
		wantChanged time.Duration
	}{
		"working and turn ended counts as done":          {snap(coretest.Working, 5*time.Second), ended, coretest.Done, 10, 10},
		"no marks leaves working":                        {snap(coretest.Working, 5*time.Second), core.Marks{}, coretest.Working, 5, 5},
		"next turn started clears it":                    {snap(coretest.Working, 5*time.Second), restarted, coretest.Working, 20, 20},
		"turn start before the record changes nothing":   {snap(coretest.Working, 30*time.Second), restarted, coretest.Working, 30, 30},
		"turn start hidden by a kind change is a change": {kindChanged, restarted, coretest.Working, 30, 20},
		"blocked is never overridden":                    {snap(coretest.Blocked, 5*time.Second), ended, coretest.Blocked, 5, 5},
		"error is never overridden":                      {snap(coretest.Error, 5*time.Second), ended, coretest.Error, 5, 5},
		"done is left alone":                             {snap(coretest.Done, 5*time.Second), ended, coretest.Done, 5, 5},
	} {
		t.Run(name, func(t *testing.T) {
			got := r.WithTurnHooks(tc.in, tc.m)
			if got.State != tc.wantState || !got.Since.Equal(at(tc.wantSince*time.Second)) || !got.ChangedAt.Equal(at(tc.wantChanged*time.Second)) {
				t.Fatalf("got %s since %v changed %v, want %s since t0+%ds changed t0+%ds", got.State, got.Since, got.ChangedAt, tc.wantState, tc.wantSince, tc.wantChanged)
			}
		})
	}
	stale := snap(coretest.Working, 5*time.Second)
	stale.OwnerMatches = false
	if got := r.WithTurnHooks(stale, ended); got.State != coretest.Working || got.Effective() != core.Unknown {
		t.Fatalf("a record whose owner is gone stays unknown: %+v", got)
	}
}
