package app

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
)

// ParseStates is the states an --until list names, with the names
// states.aliases gives (needs_input, errored) expanded.
func ParseStates(list string, st config.States) (map[core.State]bool, error) {
	aliases := map[string][]string{"needs_input": st.Aliases.NeedsInput, "errored": st.Aliases.Errored}
	want := map[core.State]bool{}
	for _, s := range strings.Split(list, ",") {
		s = strings.TrimSpace(s)
		if names, ok := aliases[s]; ok {
			for _, n := range names {
				want[core.State(n)] = true
			}
		} else if s != "" {
			want[core.State(s)] = true
		}
	}
	if len(want) == 0 {
		return nil, errors.New("--until needs at least one state")
	}
	return want, nil
}

// TurnEndUntil is the --until of a wait on a queue entry when none is given:
// states.turn_end plus needs_input and errored.
func TurnEndUntil(st config.States) string {
	return strings.Join(append(slices.Clone(st.TurnEnd), "needs_input", "errored"), ",")
}

const maxTimeoutMS = math.MaxInt64 / int64(time.Millisecond)

// TimeoutOf is a wait's --timeout in milliseconds as a duration; 0 waits for
// ever.
func TimeoutOf(ms int64) (time.Duration, error) {
	if ms < 0 || ms > maxTimeoutMS {
		return 0, fmt.Errorf("--timeout %d is out of range: use 0 to wait for ever, or up to %d milliseconds", ms, maxTimeoutMS)
	}
	return time.Duration(ms) * time.Millisecond, nil
}
