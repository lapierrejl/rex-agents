package remote

import (
	"context"
	"strings"

	"github.com/lapierrejl/rex-agents/internal/core"
)

// QueuedBy is where a queue entry's By points, and the machine it names when
// that is another, looked up by name. A By whose host cannot be looked up is
// an error: it may name another machine, so it is not mailed here.
func (d Directory) QueuedBy(ctx context.Context, by string) (core.Target, Dest, error) {
	self := d.Config.Host.Name
	_, suffix, split := core.SplitHost(by)
	if !split || self != "" && strings.EqualFold(suffix, self) {
		return parseBy(by, self, ""), Dest{}, nil
	}
	h, ok, err := d.HostNamed(ctx, suffix)
	if err != nil || !ok {
		return core.Target{Query: by}, Dest{}, err
	}
	return parseBy(by, self, h.Name), h, nil
}

// parseBy splits a queue entry's By at its last @ only when what follows is
// self or host, ignoring case, so a label holding an @ still means a pane
// here. self and host are "" when there is none.
func parseBy(by, self, host string) core.Target {
	pane, suffix, ok := core.SplitHost(by)
	if !ok {
		return core.Target{Query: by}
	}
	if self != "" && strings.EqualFold(suffix, self) {
		return core.Target{Query: pane}
	}
	if host != "" && strings.EqualFold(suffix, host) {
		return core.Target{Host: host, Query: pane}
	}
	return core.Target{Query: by, Unknown: suffix}
}
