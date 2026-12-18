package config

import (
	"fmt"
	"maps"
	"slices"
)

// splits are the directions `rex run --split` takes.
var splits = []string{"right", "left", "above", "below"}

// validateLayoutAndScreens checks what Validate's scalar rules cannot: the
// split direction, that every screen rule compiles, and that no two agents
// claim one app name.
func (c Config) validateLayoutAndScreens() error {
	ok := false
	for _, s := range splits {
		ok = ok || c.Layout.Split == s
	}
	if !ok {
		return fmt.Errorf("layout.split must be one of %v, got %q", splits, c.Layout.Split)
	}
	apps := map[string]string{}
	for _, n := range slices.Sorted(maps.Keys(c.Agents)) {
		a := c.Agents[n]
		if other, dup := apps[a.App]; dup {
			return fmt.Errorf("agents.%s.app %q is already used by agents.%s", n, a.App, other)
		}
		apps[a.App] = n
		if _, err := a.Screens(n); err != nil {
			return err
		}
	}
	return nil
}
