package remote

import (
	"context"
)

// Names is this machine's name now for each machine whose host id is in ids,
// read again when what was learned no longer names it, as after a label was
// renamed. An id that names no listed machine is left out, as is every id
// while the host list cannot be read.
func (d Directory) Names(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	entries, err := d.Entries(ctx)
	if err != nil {
		return out
	}
	cached := d.cached(ctx)
	for _, id := range ids {
		if w := d.whereabouts(ctx, cached, entries, id); w.Place == Found {
			out[id] = w.Machine.Name
		}
	}
	return out
}

// HostNamed is where a call to the machine name means goes, a name or a
// full id as Machine takes it. It fails with ErrThisMachine for this machine.
func (d Directory) HostNamed(ctx context.Context, name string) (Dest, bool, error) {
	m, found, err := d.Machine(ctx, name)
	if err != nil || !found {
		return Dest{}, false, err
	}
	to, err := m.Dest()
	return to, err == nil, err
}

// OwnID is this machine's own host id, read live from its own server: "" when
// it gives none.
func (d Directory) OwnID(ctx context.Context) (string, error) { return ownID(ctx, d.Hosts) }

func ownID(ctx context.Context, h Hosts) (string, error) {
	id, err := h.Identify(ctx, "")
	return id.Host, err
}
