package remote

import (
	"slices"
	"sort"
	"strings"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// Entry is one way to reach a machine: a [hosts] server or a label of rex's
// host list. Endpoints are the label's as rex lists them; a [hosts] server has
// none.
type Entry struct {
	Host      config.Host
	Keyed     bool
	Endpoints []string
}

// Machine is one machine as this one sees it. ID is its host id, empty when it
// gave none or shares it, in which case it is used by its name and routes
// alone. Self is this machine.
type Machine struct {
	ID   string
	Name string
	// Asked is how the machine was asked for. Typed is the name it was asked
	// for by when that is AskedByName: the Name of the Host that reaches it,
	// so what is kept under a name keeps its key.
	Asked  Asked
	Typed  string
	Self   bool
	Routes []Entry
}

// Dest is what a command is given to reach m. It fails with ErrThisMachine
// for this machine and ErrNoRoute for a machine with no route.
func (m Machine) Dest() (Dest, error) {
	switch {
	case m.Self:
		return Dest{}, ErrThisMachine
	case len(m.Routes) == 0:
		return Dest{}, ErrNoRoute
	}
	d := Dest{Name: m.Called(), Server: m.Routes[0].Host.Server, Program: m.program(), ID: m.ID, Asked: m.Asked}
	if m.ID != "" {
		d.Check = CheckID
		for _, r := range m.Routes {
			d.Routes = append(d.Routes, r.Host.Server)
		}
	}
	return d, nil
}

// Called is the name m was asked for by, else the name it is shown by.
func (m Machine) Called() string {
	if m.Asked == AskedByName {
		return m.Typed
	}
	return m.Name
}

// Ref is what to type for m on another machine's command line: its id when it
// has one, which no rename of a label can point elsewhere, else its name.
func (m Machine) Ref() string {
	if m.ID != "" {
		return m.ID
	}
	return m.Name
}

// program is the [hosts] program when a route has one, on every route.
func (m Machine) program() []string {
	for _, r := range m.Routes {
		if r.Keyed {
			return r.Host.Program
		}
	}
	return m.Routes[0].Host.Program
}

// Seen is what asking one entry who it is gave: its ids, or why not.
type Seen struct {
	Entry Entry
	ID    backend.ServerID
	Err   error
}

// SameServer reports whether a and b are one server: the same instance of the
// same host. Two machines can share a Host after a disk copy; their instances
// differ.
func SameServer(a, b backend.ServerID) bool {
	return a.Instance != "" && a.Instance == b.Instance && a.Host == b.Host
}

// AnswersAs reports whether a server that answered with seen is the machine
// to is for: any server, when to has no id.
func AnswersAs(to Dest, seen backend.ServerID) bool {
	switch to.Check {
	case CheckID:
		return seen.Host == to.ID
	default:
		return true
	}
}

// InFront reports whether seen is the server in front, which the menu
// names by its instance id.
func InFront(front string, seen backend.ServerID) bool {
	return front != "" && front == seen.Instance
}

// cluster is the answers of one machine; id is empty when it cannot be used.
type cluster struct {
	id   string
	seen []Seen
	self bool
	// shared is the host id the answers gave when another instance has it
	// too, which makes id empty: see Meeting.Shared and CachedMachine.
	shared string
}

// group puts together the answers that gave the same instance, which only one
// server has. A host id that another instance also has, ours included, is
// not used for either. An answer with an error stands alone in its own cluster
// with no id.
func group(seen []Seen, self backend.ServerID) []cluster {
	var out []cluster
	byInstance := map[string]int{}
	hosts := map[string]map[string]bool{}
	if self.Host != "" {
		hosts[self.Host] = map[string]bool{self.Instance: true}
	}
	for _, s := range seen {
		if s.Err != nil || s.ID.Instance == "" {
			out = append(out, cluster{seen: []Seen{s}})
			continue
		}
		i, ok := byInstance[s.ID.Instance]
		if !ok {
			i = len(out)
			byInstance[s.ID.Instance] = i
			out = append(out, cluster{id: s.ID.Host, self: SameServer(s.ID, self)})
			if s.ID.Host != "" {
				if hosts[s.ID.Host] == nil {
					hosts[s.ID.Host] = map[string]bool{}
				}
				hosts[s.ID.Host][s.ID.Instance] = true
			}
		}
		out[i].seen = append(out[i].seen, s)
	}
	for i := range out {
		if len(hosts[out[i].id]) > 1 {
			out[i].id, out[i].shared = "", out[i].id
		}
	}
	return out
}

// shownName is the name for the routes of one machine: a [hosts] key, else the
// shortest label, then alphabetical.
func shownName(routes []Entry) string {
	names := make([]Entry, len(routes))
	copy(names, routes)
	sort.SliceStable(names, func(i, j int) bool {
		a, b := names[i], names[j]
		switch {
		case a.Keyed != b.Keyed:
			return a.Keyed
		case len(a.Host.Name) != len(b.Host.Name) && !a.Keyed:
			return len(a.Host.Name) < len(b.Host.Name)
		}
		return strings.ToLower(a.Host.Name) < strings.ToLower(b.Host.Name)
	})
	return names[0].Host.Name
}

// routeOrder is the order to try a machine's routes: its [hosts] route, then
// the one whose name was typed, then the rest by name; one marked down goes
// last.
func routeOrder(routes []Entry, typed string, down func(Entry) bool) []Entry {
	out := slices.Clone(routes)
	rank := func(e Entry) int {
		switch {
		case down(e):
			return 3
		case e.Keyed:
			return 0
		case strings.EqualFold(e.Host.Name, typed):
			return 1
		}
		return 2
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := rank(out[i]), rank(out[j]); ri != rj {
			return ri < rj
		}
		return strings.ToLower(out[i].Host.Name) < strings.ToLower(out[j].Host.Name)
	})
	return out
}
