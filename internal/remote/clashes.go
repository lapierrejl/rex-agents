package remote

import (
	"context"
	"strings"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// Clashes are the labels of rex's host list that reach another server than
// the one their name means here: this machine, for its own host.name, or the
// machine of a [hosts] key. A label or machine that cannot be read is left
// out, as is every label while the host list cannot be read.
func (d Directory) Clashes(ctx context.Context) []string {
	listed, err := d.Hosts.Listed(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range listed {
		if meant, ok := d.meant(ctx, l.Label); ok && d.reachesOther(ctx, l.Label, meant) {
			out = append(out, l.Label)
		}
	}
	return out
}

// meant is the server the name spelled as label means here, as it answers
// now: this machine for its host.name, else the machine of a [hosts] key.
func (d Directory) meant(ctx context.Context, label string) (backend.ServerID, bool) {
	if d.isSelfName(label) {
		id, err := d.Hosts.Identify(ctx, "")
		return id, err == nil
	}
	for key, h := range d.Config.Hosts {
		if strings.EqualFold(key, label) {
			s := d.identify(ctx, Entry{Host: h})
			return s.ID, s.Err == nil
		}
	}
	return backend.ServerID{}, false
}

// reachesOther reports whether the label answers as a server other than
// meant.
func (d Directory) reachesOther(ctx context.Context, label string, meant backend.ServerID) bool {
	s := d.identify(ctx, Entry{Host: config.Host{Server: label}})
	return s.Err == nil && !SameServer(s.ID, meant)
}
