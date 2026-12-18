package config

import (
	"fmt"
	"slices"
)

// validateStates checks that the names the tool invents (the aliases and the
// screen-rule state) refer to states the rules know.
func (c Config) validateStates() error {
	known := map[string]bool{}
	for _, set := range [][]string{c.States.Rest, c.States.Working, c.States.TurnEnd, c.States.NeverType} {
		for _, s := range set {
			known[s] = true
		}
	}
	for key, list := range map[string][]string{
		"states.aliases.needs_input": c.States.Aliases.NeedsInput,
		"states.aliases.errored":     c.States.Aliases.Errored,
	} {
		if len(list) == 0 {
			return fmt.Errorf("%s must name at least one state", key)
		}
		for _, s := range list {
			if !known[s] {
				return fmt.Errorf("%s names %q, which is in none of states.rest, working, turn_end or never_type", key, s)
			}
		}
	}
	if c.States.TurnEndAs != "" && !slices.Contains(c.States.Rest, c.States.TurnEndAs) {
		return fmt.Errorf("states.turn_end_as %q must be one of states.rest", c.States.TurnEndAs)
	}
	for _, s := range c.States.NeverType {
		if s == c.States.ScreenBlocked {
			return nil
		}
	}
	return fmt.Errorf("states.screen_blocked %q must be one of states.never_type", c.States.ScreenBlocked)
}
