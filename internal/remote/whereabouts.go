package remote

import (
	"context"
	"slices"
)

// Whereabouts is where the machine with a host id is, as far as this machine
// can tell now.
type Whereabouts struct {
	Place Place
	// Machine is the machine with the id when Place is Found.
	Machine Machine
}

// Place is what this machine knows of where a host id is.
type Place int

const (
	// Found: one machine here has the id, kept or answered now.
	Found Place = iota + 1
	// Shared: two machines here answer with the id, so it names neither.
	Shared
	// Unheard: some listed route gave no answer, and none answered with the
	// id; the machine may be asleep.
	Unheard
	// Absent: every listed route is known to be another machine: it answered
	// now with another id, or is kept as one.
	Absent
)

// Whereabouts is where the machine with host id id is: the one machine kept
// for it, else what asking every entry gives. An error is the host list not
// being readable.
func (d Directory) Whereabouts(ctx context.Context, id string) (Whereabouts, error) {
	entries, err := d.Entries(ctx)
	if err != nil {
		return Whereabouts{}, err
	}
	return d.whereabouts(ctx, d.cached(ctx), entries, id), nil
}

// whereabouts is Whereabouts among entries, cached being what was kept before
// any read it makes.
func (d Directory) whereabouts(ctx context.Context, cached []CachedMachine, entries []Entry, q string) Whereabouts {
	if m, ok := d.cachedByID(ctx, cached, entries, q); ok {
		return Whereabouts{Place: Found, Machine: m}
	}
	return locate(q, d.Meet(ctx, entries, ListedAs(entries)), cached, entries)
}

// locate is where the machine whose host id is q is, from a read of every
// entry and what was kept before it.
func locate(q string, meetings []Meeting, cached []CachedMachine, entries []Entry) Whereabouts {
	for _, m := range meetings {
		switch {
		case m.Machine.ID == q:
			return Whereabouts{Place: Found, Machine: m.Machine}
		case m.Shared == q:
			return Whereabouts{Place: Shared}
		}
	}
	for _, e := range entries {
		if !another(e, meetings, cached, q) {
			return Whereabouts{Place: Unheard}
		}
	}
	return Whereabouts{Place: Absent}
}

// another reports whether the route e is known to be a machine without id q:
// it answered in this read, which found q nowhere, or it is kept, with the
// endpoints it has now, as a machine with another id.
func another(e Entry, meetings []Meeting, cached []CachedMachine, q string) bool {
	if slices.ContainsFunc(meetings, func(m Meeting) bool { return hasRoute(m.Answered, e.route()) }) {
		return true
	}
	c, ok := recordOf(cached, e.route())
	if !ok || c.ID == q {
		return false
	}
	i := slices.IndexFunc(c.Routes, func(r CachedRoute) bool { return r.route() == e.route() })
	_, listed := listedNow([]Entry{e}, c.Routes[i])
	return listed
}

// kept reports whether anything was kept for id q.
func kept(cached []CachedMachine, q string) bool {
	return slices.ContainsFunc(cached, func(c CachedMachine) bool { return c.ID == q })
}
