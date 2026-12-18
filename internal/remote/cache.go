package remote

import (
	"fmt"
	"slices"
)

// CachedRoute is one way to a machine, kept with the endpoints rex listed for
// it so a label moved to another endpoint is noticed.
type CachedRoute struct {
	Route     string   `json:"route"`
	Endpoints []string `json:"endpoints,omitempty"`
	Down      bool     `json:"down,omitempty"`
}

// CachedMachine is what one read learned of a machine: the routes that
// answered with one host id and one instance id. Its State is one of two:
//
//   - KeptOne: no read has found its id at a route outside it. The id names
//     it, whether the read asked every route or only some, such as one typed
//     name: a clone that was never read beside it could be taken for it.
//   - KeptShared: the id was also found at a route outside it, in the same read or
//     another. Each of its routes is used by its name alone, with no id.
//
// A read that finds an id at a route outside a kept machine makes every
// machine kept with that id KeptShared. A route that answers again is replaced
// by what it answered; one no longer listed is dropped; Forget drops every
// machine with an id.
type CachedMachine struct {
	ID     string        `json:"id"`
	Routes []CachedRoute `json:"routes"`
	State  KeptState     `json:"state,omitempty"`
}

// KeptState is how far a kept machine's id names it: see CachedMachine.
type KeptState int

const (
	KeptOne KeptState = iota
	KeptShared
)

var keptStateNames = []string{KeptOne: "proven", KeptShared: "shared"}

func (s KeptState) MarshalText() ([]byte, error) {
	if int(s) < 0 || int(s) >= len(keptStateNames) {
		return nil, fmt.Errorf("no kept state %d", int(s))
	}
	return []byte(keptStateNames[s]), nil
}

func (s *KeptState) UnmarshalText(b []byte) error {
	i := slices.Index(keptStateNames, string(b))
	if i < 0 {
		return fmt.Errorf("no kept state %q", b)
	}
	*s = KeptState(i)
	return nil
}

// usableByID reports whether the id names this machine.
func (c CachedMachine) usableByID() bool { return c.State == KeptOne }

// keptWith reports whether c was kept as one machine, read in one pass, with
// one of routes.
func (c CachedMachine) keptWith(routes []Entry) bool {
	return c.State != KeptShared && slices.ContainsFunc(routes, func(e Entry) bool { return hasRoute(c.Routes, e.route()) })
}

// asShared is c once its id has been found at a route outside it.
func (c CachedMachine) asShared() CachedMachine {
	c.State = KeptShared
	return c
}

// forRoute is what c says of the route e: all of c, or for a shared machine
// e's route alone, with no id.
func (c CachedMachine) forRoute(e Entry) CachedMachine {
	if c.State != KeptShared {
		return c
	}
	i := slices.IndexFunc(c.Routes, func(r CachedRoute) bool { return r.route() == e.route() })
	if i < 0 {
		return CachedMachine{}
	}
	return CachedMachine{Routes: []CachedRoute{c.Routes[i]}}
}

// onRoute is anything that names a route: what rex -S is given.
type onRoute interface{ route() string }

func (e Entry) route() string       { return e.Host.Server }
func (s Seen) route() string        { return s.Entry.Host.Server }
func (r CachedRoute) route() string { return r.Route }

// hasRoute reports whether any of xs is route.
func hasRoute[T onRoute](xs []T, route string) bool {
	return slices.ContainsFunc(xs, func(x T) bool { return x.route() == route })
}

// recordOf is the kept machine route is one of.
func recordOf(cached []CachedMachine, route string) (CachedMachine, bool) {
	i := slices.IndexFunc(cached, func(c CachedMachine) bool { return hasRoute(c.Routes, route) })
	if i < 0 {
		return CachedMachine{}, false
	}
	return cached[i], true
}

// onlyKept is the kept machine with id q when it is the only one kept with
// that id and its id names it.
func onlyKept(cached []CachedMachine, q string) (CachedMachine, bool) {
	var found []CachedMachine
	for _, c := range cached {
		if c.ID == q {
			found = append(found, c)
		}
	}
	if len(found) != 1 || !found[0].usableByID() || len(found[0].Routes) == 0 {
		return CachedMachine{}, false
	}
	return found[0], true
}

// shareKnown is cs with the id taken from a cluster when a kept machine has
// that id at a route outside it, unless that machine was kept as one with the
// cluster's routes. An id answered at two routes is used only once both have
// answered the same read, as one server. A route that answered in this read
// is judged by its answer, not by what was kept for it.
func shareKnown(cs []cluster, cached []CachedMachine, listed Listed) []cluster {
	out := slices.Clone(cs)
	answered := answeredIn(cs)
	for i, c := range out {
		if c.id == "" {
			continue
		}
		routes := clusterRoutes(c)
		for _, k := range cached {
			if k.ID == c.id && hasRouteOutside(k, routes, listed, answered) && !k.keptWith(routes) {
				out[i].id, out[i].shared = "", c.id
			}
		}
	}
	return out
}

func clusterRoutes(c cluster) []Entry {
	out := make([]Entry, len(c.seen))
	for i, s := range c.seen {
		out[i] = s.Entry
	}
	return out
}

// answeredIn is the routes that gave their ids in this read.
func answeredIn(cs []cluster) map[string]bool {
	out := map[string]bool{}
	for _, c := range cs {
		for _, s := range c.seen {
			if s.Err == nil {
				out[s.route()] = true
			}
		}
	}
	return out
}

// hasRouteOutside reports whether k has a route that is not one of routes, did
// not answer in this read, and is still listed.
func hasRouteOutside(k CachedMachine, routes []Entry, listed Listed, answered map[string]bool) bool {
	for _, r := range k.Routes {
		if !listed.stillListed(r) || answered[r.Route] {
			continue
		}
		if !hasRoute(routes, r.Route) {
			return true
		}
	}
	return false
}

// keptMeeting is the meeting with an id that the route e was kept with, as
// one machine read in one pass.
func keptMeeting(ms []Meeting, cached []CachedMachine, e Entry) (int, bool) {
	k, ok := recordOf(cached, e.route())
	if !ok {
		return 0, false
	}
	for j, m := range ms {
		if m.Machine.ID != "" && m.Machine.ID == k.ID && k.keptWith(m.Machine.Routes) {
			return j, true
		}
	}
	return 0, false
}

// Listed is every entry there is, when rex's host list could be read. When it
// could not, a route missing from it may still be listed.
type Listed struct {
	entries []Entry
	known   bool
}

// ListedAs is a known host list: entries is every entry there is.
func ListedAs(entries []Entry) Listed { return Listed{entries: entries, known: true} }

// ListUnknown is a host list that could not be read.
func ListUnknown() Listed { return Listed{} }

// stillListed reports whether r may still be listed: it is, with the endpoints
// recorded for it, or the list is not known.
func (l Listed) stillListed(r CachedRoute) bool {
	_, ok := listedNow(l.entries, r)
	return !l.known || ok
}

// listedNow is the entry a cached route still is: listed as a [hosts] server
// or a label, with the endpoints it was recorded with.
func listedNow(entries []Entry, r CachedRoute) (Entry, bool) {
	for _, e := range entries {
		if e.route() == r.Route && slices.Equal(e.Endpoints, r.Endpoints) {
			return e, true
		}
	}
	return Entry{}, false
}

// rebuild is what Routes holds after meetings: the record of each meeting, then the rest of every cached machine, minus the routes that are
// no longer listed. Nothing from two reads is joined into one
// machine; an id one meeting shares makes every machine kept with it shared.
func rebuild(cached []CachedMachine, meetings []Meeting, listed Listed) []CachedMachine {
	touched := map[string]bool{}
	shared := map[string]bool{}
	var out []CachedMachine
	for _, m := range meetings {
		for _, s := range m.Answered {
			touched[s.route()] = true
		}
		if m.Shared != "" {
			shared[m.Shared] = true
		}
		c, ok := record(m)
		if !ok {
			continue
		}
		for _, r := range c.Routes {
			touched[r.Route] = true
		}
		out = append(out, c)
	}
	for _, c := range cached {
		if c.Routes = untouched(c.Routes, touched, listed); len(c.Routes) == 0 {
			continue
		}
		if shared[c.ID] {
			c = c.asShared()
		}
		out = append(out, c)
	}
	return out
}

// record is what is kept of a meeting: a machine with an id and each of its
// routes as it answered, or the routes that answered with an id another
// machine has too. A route that gave nothing teaches nothing.
func record(m Meeting) (CachedMachine, bool) {
	if m.Machine.Self || len(m.Answered) == 0 {
		return CachedMachine{}, false
	}
	switch {
	case m.Shared != "":
		c := CachedMachine{ID: m.Shared, State: KeptShared}
		for _, s := range m.Answered {
			c.Routes = append(c.Routes, CachedRoute{Route: s.route(), Endpoints: s.Entry.Endpoints})
		}
		return c, true
	case m.Machine.ID != "":
		c := CachedMachine{ID: m.Machine.ID}
		for _, r := range m.Machine.Routes {
			c.Routes = append(c.Routes, CachedRoute{Route: r.route(), Endpoints: r.Endpoints, Down: hasRoute(m.Failed, r.route())})
		}
		return c, true
	}
	return CachedMachine{}, false
}

// untouched are the routes this read kept nothing new for, and that are
// still listed.
func untouched(routes []CachedRoute, touched map[string]bool, listed Listed) []CachedRoute {
	var out []CachedRoute
	for _, r := range routes {
		if !touched[r.Route] && listed.stillListed(r) {
			out = append(out, r)
		}
	}
	return out
}

func sameCache(a, b []CachedMachine) bool {
	return slices.EqualFunc(a, b, func(x, y CachedMachine) bool {
		return x.ID == y.ID && x.State == y.State && slices.EqualFunc(x.Routes, y.Routes, func(p, q CachedRoute) bool {
			return p.Route == q.Route && p.Down == q.Down && slices.Equal(p.Endpoints, q.Endpoints)
		})
	})
}
