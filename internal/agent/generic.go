package agent

import "github.com/lapierrejl/rex-agents/internal/config"

// GenericName is the adapter for a pane whose program matches no adapter.
const GenericName = "generic"

// generic maps the OSC 7501 record as reported: no input box, no screen
// rules, no hook.
func newGeneric(set Settings) *Adapter {
	h, _ := build(GenericName, config.Agent{}, set, nil)
	return h
}
