package app

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// AgentRow is one pane in a listing.
type AgentRow struct {
	Pane    string `json:"pane"`
	Session string `json:"session"`
	Label   string `json:"label"`
	// Name is what to call the agent, and Doing what it says it is doing.
	Name    string `json:"name"`
	Doing   string `json:"doing"`
	Tab     string `json:"tab"`
	Harness string `json:"harness"`
	State   string `json:"state"`
	Kind    string `json:"kind,omitempty"`
	Msg     string `json:"msg,omitempty"`
	// Queue and Unread are omitted for a pane on another machine.
	Queue  *int `json:"queue,omitempty"`
	Unread *int `json:"unread,omitempty"`

	Cwd          string `json:"cwd"`
	SessionLabel string `json:"session_label"`
	TabID        string `json:"tab_id"`
	// Waiting is whether the pane is in a state nothing may be typed in.
	Waiting bool `json:"waiting"`
	// Working is whether the pane is in a working state: in a turn interrupt
	// can stop.
	Working bool `json:"working"`
	// Host is the machine the pane is on, as a person reads it; empty for this
	// one. HostID is its host id when it has a usable one.
	Host   string `json:"host,omitempty"`
	HostID string `json:"host_id,omitempty"`
	// Target is the value for -w that reaches the pane, and Machine the one for
	// --host that reaches its machine: the id when there is one, so a
	// renamed label cannot send either to another machine. Machine is empty
	// for this one.
	Target  string `json:"target"`
	Machine string `json:"machine,omitempty"`
}

// Lister lists the agents on one server.
type Lister struct {
	Backend  backend.Backend
	Adapters *agent.Registry
	Rules    core.Rules
	Counts   Counter
}

// Counter gives a listed pane's queue depth and unread count.
type Counter interface {
	Count(ctx context.Context, ref backend.PaneRef) (queue, unread *int, err error)
}

// StoreCounts counts from this machine's stores.
type StoreCounts struct {
	Queue store.QueueStore
	Mail  store.MailStore
}

func (c StoreCounts) Count(ctx context.Context, ref backend.PaneRef) (queue, unread *int, err error) {
	q, err := c.Queue.List(ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	sum, err := c.Mail.Summary(ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	nq, nu := len(q), len(sum.Unread)
	return &nq, &nu, nil
}

// Uncounted leaves both counts out, for a pane on another machine, whose
// stores are not read from here.
type Uncounted struct{}

func (Uncounted) Count(context.Context, backend.PaneRef) (queue, unread *int, err error) {
	return nil, nil, nil
}

// Which is which panes a listing holds.
type Which int

const (
	// Agents are the panes that report a status and have an adapter.
	Agents Which = iota
	// Reporting are all the panes that report a status.
	Reporting
)

func (w Which) holds(ps PaneState) bool {
	return ps.Rec != nil && (ps.Adapted || w == Reporting)
}

// List is the panes which names.
func (l Lister) List(ctx context.Context, which Which) ([]AgentRow, error) {
	rows, _, err := l.read(ctx, which)
	return rows, err
}

// read is List and the ids of the server it read.
func (l Lister) read(ctx context.Context, which Which) ([]AgentRow, backend.ServerID, error) {
	snap, err := l.Backend.Snapshot(ctx, "")
	if err != nil {
		return nil, backend.ServerID{}, err
	}
	rows := []AgentRow{}
	for _, s := range snap.Panes {
		ps := fromSnapshot(l.Adapters, s)
		if !which.holds(ps) {
			continue
		}
		row := AgentRow{
			Pane: s.Ref.Pane, Session: s.Ref.Session, Label: s.Label, Tab: s.TabLabel,
			Name:    core.AgentName(s.Label, s.FgName, s.Title, s.TabLabel, ps.Adapter.Name(), ps.Rec.App),
			Doing:   core.Doing(ps.Rec.Msg),
			Harness: ps.Adapter.Name(), State: string(ps.State), Kind: ps.Rec.Kind, Msg: ps.Rec.Msg,
			Cwd: s.Cwd, SessionLabel: s.SessionLabel, TabID: s.TabID, Waiting: waiting(l.Rules, ps),
			Working: l.Rules.IsWorking(ps.State),
			Target:  s.Ref.Pane,
		}
		if row.Queue, row.Unread, err = l.Counts.Count(ctx, s.Ref); err != nil {
			return nil, backend.ServerID{}, err
		}
		rows = append(rows, row)
	}
	numberTwins(rows)
	return rows, snap.Server, nil
}

// numberTwins gives rows that read the same in one session ` #1`, ` #2`... in
// the order their panes were made. The rows are of one machine.
func numberTwins(rows []AgentRow) {
	type key struct{ session, name string }
	twins := map[key][]int{}
	for i, r := range rows {
		k := key{r.Session, r.Name}
		twins[k] = append(twins[k], i)
	}
	for _, at := range twins {
		if len(at) < 2 {
			continue
		}
		sort.SliceStable(at, func(a, b int) bool {
			x, y := rows[at[a]], rows[at[b]]
			if x.TabID != y.TabID {
				return x.TabID < y.TabID
			}
			return x.Pane < y.Pane
		})
		for n, i := range at {
			rows[i].Name += fmt.Sprintf(" #%d", n+1)
		}
	}
}

// Unreachable is another machine that could not be listed.
type Unreachable struct {
	Host   string `json:"host"`
	HostID string `json:"host_id,omitempty"`
	Error  string `json:"error"`
}

// Everywhere lists local's agents, then each other machine's, read through
// that machine's multiplexer alone, all at once and each within
// remote.list_timeout. Only local's failure is an error. A machine is the
// one its servers say they are, by host id and instance id, so one reached by
// two names is listed once and this machine's own, reached by any name, not
// at all.
type Everywhere struct {
	Config    config.Config
	Directory remote.Directory
	Servers   backend.Servers
	Local     Lister
}

// seenRows is what asking one entry gave: its rows, or why not.
type seenRows struct {
	rows []AgentRow
	id   backend.ServerID
	err  error
}

func (e Everywhere) List(ctx context.Context, which Which) ([]AgentRow, []Unreachable, error) {
	entries, listErr := e.Directory.Entries(ctx)
	read := make(map[string]seenRows, len(entries))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, entry := range entries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := e.listOn(ctx, entry.Host, which)
			mu.Lock()
			read[entry.Host.Name] = got
			mu.Unlock()
		}()
	}
	rows, self, err := e.Local.read(ctx, which)
	wg.Wait()
	if err != nil {
		return nil, nil, err
	}
	meetings := e.learn(ctx, self, seen(entries, read), entries, listErr)
	rows, unreachable := mergeMachines(rows, meetings, read)
	return rows, unreachable, nil
}

// learn records what the listing read. Without the host list it read only the
// [hosts] machines, which says nothing of the labels it could not see.
func (e Everywhere) learn(ctx context.Context, self backend.ServerID, seen []remote.Seen, entries []remote.Entry, listErr error) []remote.Meeting {
	listed := remote.ListedAs(entries)
	if listErr != nil {
		listed = remote.ListUnknown()
	}
	return e.Directory.Learn(ctx, self, seen, listed)
}

func seen(entries []remote.Entry, read map[string]seenRows) []remote.Seen {
	out := make([]remote.Seen, len(entries))
	for i, entry := range entries {
		r := read[entry.Host.Name]
		out[i] = remote.Seen{Entry: entry, ID: r.id, Err: r.err}
	}
	return out
}

func (e Everywhere) listOn(ctx context.Context, h config.Host, which Which) seenRows {
	timeout := e.Config.Remote.ListTimeout.Std()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	rows, id, err := Lister{Backend: e.Servers.Server(h.Server), Adapters: e.Local.Adapters, Rules: e.Local.Rules, Counts: Uncounted{}}.read(ctx, which)
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		err = noAnswer(timeout)
	}
	return seenRows{rows: rows, id: id, err: err}
}

// onMachine is r, a row read on m, with where it is and how to reach it.
func onMachine(m remote.Machine, r AgentRow) AgentRow {
	r.Host, r.HostID = m.Name, m.ID
	r.Machine = m.Ref()
	r.Target = r.Pane + "@" + m.Ref()
	return r
}

// mergeMachines adds each machine's rows to rows, naming it as their host,
// except a pane already listed and this machine's own, and reports the
// machines that gave an error and no route of which answered.
func mergeMachines(rows []AgentRow, meetings []remote.Meeting, read map[string]seenRows) ([]AgentRow, []Unreachable) {
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.Pane] = true
	}
	unreachable := []Unreachable{}
	for _, m := range meetings {
		switch {
		case m.Machine.Self:
			continue
		case len(m.Answered) == 0:
			unreachable = append(unreachable, Unreachable{Host: m.Machine.Name, HostID: m.Machine.ID, Error: m.Failed[0].Err.Error()})
			continue
		}
		for _, r := range read[m.Answered[0].Entry.Host.Name].rows {
			if !seen[r.Pane] {
				seen[r.Pane] = true
				rows = append(rows, onMachine(m.Machine, r))
			}
		}
	}
	return rows, unreachable
}

type noAnswer time.Duration

func (d noAnswer) Error() string { return "no answer within " + time.Duration(d).String() }
