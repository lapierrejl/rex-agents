package remote

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
)

// Directory says which machine a name or an id means. A name is turned into
// an id once, where it is typed; what is learned is kept in Routes.
type Directory struct {
	Config config.Config
	Hosts  Hosts
	Routes Routes
	// Warn is told of a Routes that cannot be read or written, which leaves
	// the cache empty and fails no command; nil tells nobody.
	Warn func(error)
}

func (d Directory) cached(ctx context.Context) []CachedMachine {
	c, err := d.Routes.Load(ctx)
	if err != nil {
		d.warn(err)
		return nil
	}
	return c
}

func (d Directory) keep(ctx context.Context, machines []CachedMachine) {
	if err := d.Routes.Save(ctx, machines); err != nil {
		d.warn(err)
	}
}

func (d Directory) warn(err error) {
	if d.Warn != nil {
		d.Warn(err)
	}
}

// Entries are the ways this machine can reach another: its [hosts], then the
// labels of rex's host list. When the list cannot be read only the [hosts]
// are returned, with the error.
func (d Directory) Entries(ctx context.Context) ([]Entry, error) {
	listed, err := d.Hosts.Listed(ctx)
	labels := make([]string, len(listed))
	for i, l := range listed {
		labels[i] = l.Label
	}
	return d.entries(d.Config.Entries(labels), listed), err
}

func (d Directory) entries(hosts []config.Host, listed []ListedHost) []Entry {
	out := make([]Entry, len(hosts))
	for i, h := range hosts {
		_, keyed := d.Config.Hosts[h.Name]
		out[i] = Entry{Host: h, Keyed: keyed}
		for _, l := range listed {
			if !keyed && l.Label == h.Name {
				out[i].Endpoints = l.Endpoints
			}
		}
	}
	return out
}

func find(entries []Entry, name string) (Entry, bool) {
	for _, e := range entries {
		if strings.EqualFold(e.Host.Name, name) {
			return e, true
		}
	}
	return Entry{}, false
}

// Machine is the one machine name means: an entry's name or a full id. found
// is false when it means none. This machine is a Machine with Self set. An
// error is the host list not being readable, which a name in [hosts] does not
// need, or an id that two machines answer with.
func (d Directory) Machine(ctx context.Context, name string) (Machine, bool, error) {
	if e, ok := find(d.entries(d.Config.Entries(nil), nil), name); ok {
		return d.known(ctx, e, name, ListUnknown()), true, nil
	}
	entries, err := d.Entries(ctx)
	if err != nil {
		return Machine{}, false, err
	}
	if e, ok := find(entries, name); ok {
		return d.known(ctx, e, name, ListedAs(entries)), true, nil
	}
	cached := d.cached(ctx)
	return d.whereabouts(ctx, cached, entries, name).machine(name, cached)
}

// machine is w as Machine gives it for the id q: an id two machines answer
// with names neither, and one whose kept routes now all answer as other
// machines is a changed machine.
func (w Whereabouts) machine(q string, cached []CachedMachine) (Machine, bool, error) {
	switch {
	case w.Place == Found:
		return w.Machine, true, nil
	case w.Place == Shared:
		return Machine{}, false, &SharedIDError{ID: q}
	case w.Place == Absent && kept(cached, q):
		return Machine{}, false, &ChangedError{Name: q}
	}
	return Machine{}, false, nil
}

// known is the machine e is a route of, typed being the name it was asked for
// by: the cached one, else what asking e alone gives, once. A machine that
// gives no id is used by its name.
func (d Directory) known(ctx context.Context, e Entry, typed string, listed Listed) Machine {
	m, ok := d.fromCache(ctx, d.cached(ctx), e, typed, listed)
	if !ok {
		m = d.learn(ctx, e, typed, listed)
	}
	m.Asked, m.Typed = AskedByName, e.Host.Name
	return m
}

// learn asks e alone who it is. What it answers is kept for e on its own:
// a read of one route cannot show that another route is the same machine.
func (d Directory) learn(ctx context.Context, e Entry, typed string, listed Listed) Machine {
	seen, self := d.ask(ctx, []Entry{e})
	for _, mt := range d.Learn(ctx, self, seen, listed) {
		if hasRoute(mt.Machine.Routes, e.route()) {
			return mt.Machine.named(typed)
		}
	}
	return Machine{Name: e.Host.Name, Routes: []Entry{e}}
}

func (m Machine) named(typed string) Machine {
	m.Routes = routeOrder(m.Routes, typed, func(Entry) bool { return false })
	return m
}

// cachedByID is the machine kept for id q when its id names it.
func (d Directory) cachedByID(ctx context.Context, cached []CachedMachine, entries []Entry, q string) (Machine, bool) {
	c, ok := onlyKept(cached, q)
	if !ok {
		return Machine{}, false
	}
	for _, e := range entries {
		if e.route() != c.Routes[0].Route {
			continue
		}
		if m, ok := d.fromCache(ctx, cached, e, "", ListedAs(entries)); ok {
			return m, true
		}
	}
	return Machine{}, false
}

// Target is where -w q points: the machine it names when that is another one.
// An @HOST naming no machine stays in the pane query, as Unknown.
func (d Directory) Target(ctx context.Context, q string) (core.Target, Machine, error) {
	pane, host, ok := core.SplitHost(q)
	if !ok {
		return core.Target{Query: q}, Machine{}, nil
	}
	if d.isSelfName(host) {
		return core.Target{Query: pane}, Machine{Self: true}, nil
	}
	m, found, err := d.Machine(ctx, host)
	switch {
	case err != nil:
		return core.Target{}, Machine{}, err
	case m.Self:
		return core.Target{Query: pane}, m, nil
	case !found:
		return core.Target{Query: q, Unknown: host}, Machine{}, nil
	}
	return core.Target{Host: m.Called(), Query: pane}, m, nil
}

func (d Directory) isSelfName(name string) bool {
	return d.Config.Host.Name != "" && strings.EqualFold(name, d.Config.Host.Name)
}

// Host is the machine --host name means: this one when name is empty or its
// own. It fails with ErrReservedHost, ErrUnknownHost or the lookup's error.
func (d Directory) Host(ctx context.Context, name string) (Machine, error) {
	if name == "" || d.isSelfName(name) {
		return Machine{Self: true}, nil
	}
	if backend.IsLocalHost(name) {
		return Machine{}, ErrReservedHost
	}
	m, found, err := d.Machine(ctx, name)
	switch {
	case err != nil:
		return Machine{}, err
	case !found:
		return Machine{}, ErrUnknownHost
	}
	return m, nil
}

// Meeting is one machine and what each of its routes answered: the routes that
// gave their ids, and those that failed.
type Meeting struct {
	Machine  Machine
	Answered []Seen
	Failed   []Seen
	// Shared is the host id this machine answered with when another one
	// does too, which is why Machine has no ID: it is kept as KeptShared (see
	// CachedMachine).
	Shared string
}

// Meet asks every entry who it is, all at once and each within
// remote.list_timeout, and learns from the answers.
func (d Directory) Meet(ctx context.Context, entries []Entry, listed Listed) []Meeting {
	seen, self := d.ask(ctx, entries)
	return d.Learn(ctx, self, seen, listed)
}

// ask reads each entry's ids and this machine's own, at once.
func (d Directory) ask(ctx context.Context, entries []Entry) ([]Seen, backend.ServerID) {
	seen := make([]Seen, len(entries))
	var self backend.ServerID
	var wg sync.WaitGroup
	for i, e := range entries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			seen[i] = d.identify(ctx, e)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		self, _ = d.Hosts.Identify(ctx, "")
	}()
	wg.Wait()
	return seen, self
}

func (d Directory) identify(ctx context.Context, e Entry) Seen {
	ctx, cancel := context.WithTimeout(ctx, d.Config.Remote.ListTimeout.Std())
	defer cancel()
	id, err := d.Hosts.Identify(ctx, e.Host.Server)
	return Seen{Entry: e, ID: id, Err: err}
}

// Learn groups the answers of a read of some or every entry into machines,
// keeps those with an id in Routes when that changes anything, and names each
// machine. self is this machine's own ids, as read in the same pass.
func (d Directory) Learn(ctx context.Context, self backend.ServerID, seen []Seen, listed Listed) []Meeting {
	cached := d.cached(ctx)
	clusters := shareKnown(group(seen, self), cached, listed)
	meetings := d.named(attachFailed(assemble(clusters), cached))
	if next := rebuild(cached, meetings, listed); !sameCache(cached, next) {
		d.keep(ctx, next)
	}
	return meetings
}

// assemble is one meeting for each cluster.
func assemble(cs []cluster) []Meeting {
	out := make([]Meeting, len(cs))
	for i, c := range cs {
		out[i] = Meeting{Machine: Machine{ID: c.id, Self: c.self}, Shared: c.shared}
		for _, s := range c.seen {
			out[i].Machine.Routes = append(out[i].Machine.Routes, s.Entry)
			if s.Err != nil {
				out[i].Failed = append(out[i].Failed, s)
			} else {
				out[i].Answered = append(out[i].Answered, s)
			}
		}
	}
	return out
}

// attachFailed joins a route that gave nothing to the machine that answered
// when an earlier read found them one machine, so its error is not reported
// when another route of the machine answered.
func attachFailed(ms []Meeting, cached []CachedMachine) []Meeting {
	in := slices.Clone(ms)
	joined := make([]bool, len(in))
	for i, m := range in {
		if len(m.Answered) != 0 || len(m.Failed) != 1 {
			continue
		}
		if j, ok := keptMeeting(in, cached, m.Failed[0].Entry); ok {
			in[j].Machine.Routes = append(slices.Clip(in[j].Machine.Routes), m.Failed[0].Entry)
			in[j].Failed = append(slices.Clip(in[j].Failed), m.Failed[0])
			joined[i] = true
		}
	}
	var out []Meeting
	for i, m := range in {
		if !joined[i] {
			out = append(out, m)
		}
	}
	return out
}

// named gives each machine its shown name and its routes their order.
func (d Directory) named(ms []Meeting) []Meeting {
	out := slices.Clone(ms)
	for i, m := range out {
		out[i].Machine.Name = d.shown(m.Machine)
		out[i].Machine.Routes = routeOrder(m.Machine.Routes, "", func(e Entry) bool { return hasRoute(m.Failed, e.route()) })
	}
	return out
}

// shown is the name m is shown and typed by: its own, or its full id when
// that name is this machine's, which typed means this machine.
func (d Directory) shown(m Machine) string {
	name := shownName(m.Routes)
	if m.ID != "" && d.isSelfName(name) {
		return m.ID
	}
	return name
}

// fromCache is the cached machine e is a route of, with the cached routes that
// are listed now with the endpoints recorded for them. The host list is read,
// when listed does not know it, only for a machine with more than one route.
func (d Directory) fromCache(ctx context.Context, cached []CachedMachine, e Entry, typed string, listed Listed) (Machine, bool) {
	c, ok := recordOf(cached, e.route())
	if !ok {
		return Machine{}, false
	}
	c = c.forRoute(e)
	entries := []Entry{e}
	if len(c.Routes) > 1 {
		entries = listed.entries
		if !listed.known {
			entries, _ = d.Entries(ctx)
		}
	}
	return d.listedMachine(c, e, typed, entries)
}

// listedMachine is c as a Machine, with the routes that entries still list as
// recorded, when e is one of them.
func (d Directory) listedMachine(c CachedMachine, e Entry, typed string, entries []Entry) (Machine, bool) {
	m := Machine{ID: c.ID}
	down := map[string]bool{}
	for _, r := range c.Routes {
		if live, ok := listedNow(entries, r); ok {
			m.Routes = append(m.Routes, live)
			down[r.Route] = r.Down
		}
	}
	if !hasRoute(m.Routes, e.route()) {
		return Machine{}, false
	}
	m.Name = d.shown(m)
	m.Routes = routeOrder(m.Routes, typed, func(r Entry) bool { return down[r.route()] })
	return m, true
}

// Forget drops what is kept for the machine with this id.
func (d Directory) Forget(ctx context.Context, id string) {
	cached := d.cached(ctx)
	var next []CachedMachine
	for _, c := range cached {
		if c.ID != id {
			next = append(next, c)
		}
	}
	if len(next) != len(cached) {
		d.keep(ctx, next)
	}
}

// MarkRoute records whether a route of the machine with this id was
// unreachable, writing only when that changes what is kept.
func (d Directory) MarkRoute(ctx context.Context, id, route string, down bool) {
	cached := d.cached(ctx)
	changed := false
	for i, c := range cached {
		if c.ID != id {
			continue
		}
		routes := append([]CachedRoute(nil), c.Routes...)
		for j, r := range routes {
			if r.Route == route && r.Down != down {
				routes[j].Down, changed = down, true
			}
		}
		cached[i].Routes = routes
	}
	if changed {
		d.keep(ctx, cached)
	}
}

// Lists reports whether any of names, each a name or an id, is the machine
// host.
func (d Directory) Lists(ctx context.Context, host Machine, names []string) bool {
	for _, n := range names {
		if m, found, err := d.Machine(ctx, n); err == nil && found && sameMachine(m, host) {
			return true
		}
	}
	return false
}

// sameMachine reports whether m is the machine host: by id when both have
// one, else by name, which is all a machine with no id has.
func sameMachine(m, host Machine) bool {
	if m.ID != "" && host.ID != "" {
		return m.ID == host.ID
	}
	return strings.EqualFold(m.Name, host.Called())
}
