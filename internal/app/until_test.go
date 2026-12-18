package app

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
)

func TestParseStatesExpandsTheAliasesAndKeepsPlainNames(t *testing.T) {
	st := config.Defaults().States
	st.Aliases = config.Aliases{NeedsInput: []string{"stuck", "gone"}, Errored: []string{"broken"}}
	got, err := ParseStates(" needs_input, idle ,errored,,", st)
	want := map[core.State]bool{"stuck": true, "gone": true, "idle": true, "broken": true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := ParseStates(" , ", st); err == nil || !strings.Contains(err.Error(), "at least one state") {
		t.Fatalf("an empty list: %v", err)
	}
}

func TestTurnEndUntilIsTheTurnEndStatesWithBothAliases(t *testing.T) {
	st := config.Defaults().States
	st.TurnEnd = []string{"done", "idle"}
	if got := TurnEndUntil(st); got != "done,idle,needs_input,errored" {
		t.Fatalf("%q", got)
	}
}

func TestTimeoutOf(t *testing.T) {
	if d, err := TimeoutOf(1500); err != nil || d != 1500*time.Millisecond {
		t.Fatalf("%v %v", d, err)
	}
	for _, ms := range []int64{-1, maxTimeoutMS + 1} {
		if _, err := TimeoutOf(ms); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("%d: %v", ms, err)
		}
	}
}
