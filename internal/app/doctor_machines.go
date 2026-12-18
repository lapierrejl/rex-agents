package app

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

// MachinesCheck is the connection to each other machine: one read-only
// list-agents there, all machines at once. A connection that does not work
// is a warning, never a failure, since it does not break this machine.
type MachinesCheck struct {
	Directory remote.Directory
	Client    remote.Client
}

func (c MachinesCheck) Run(ctx context.Context) []CheckResult {
	machines := others(meetAll(ctx, c.Directory))
	results := make([]CheckResult, len(machines))
	var wg sync.WaitGroup
	for i, m := range machines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = c.check(ctx, m)
		}()
	}
	wg.Wait()
	return results
}

// meetAll asks every machine this one knows who it is.
func meetAll(ctx context.Context, d remote.Directory) []remote.Meeting {
	entries, err := d.Entries(ctx)
	listed := remote.ListedAs(entries)
	if err != nil {
		listed = remote.ListUnknown()
	}
	return d.Meet(ctx, entries, listed)
}

// others are the machines met other than this one, by name.
func others(meetings []remote.Meeting) []remote.Machine {
	var out []remote.Machine
	for _, m := range meetings {
		if !m.Machine.Self {
			out = append(out, m.Machine)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// check calls list-agents on m, from this machine.
func (c MachinesCheck) check(ctx context.Context, m remote.Machine) CheckResult {
	to, err := m.Dest()
	if err != nil {
		return c.result(m.Name, remote.Reply{}, err)
	}
	reply, err := c.Client.Call(ctx, to, remote.Origin{Host: c.Directory.Config.Host.Name}, []string{"list-agents"}, 0)
	return c.result(m.Name, reply, err)
}

func (c MachinesCheck) result(name string, reply remote.Reply, err error) CheckResult {
	r := CheckResult{Name: "machine " + name, Status: CheckWarn, Connection: true}
	notReached := "run rex hosts check " + name + "; wake it or bring it back on the network"
	var ce *remote.CallError
	var needsName *remote.NeedsNameError
	cause := err
	if errors.As(err, &ce) {
		cause = ce.Err
	}
	switch {
	case err == nil && reply.Exit == 0:
		r.Status, r.Detail = CheckOK, "reached; it knows this machine"
	// An unreachable call is also of kind NoReply, so it is tested first.
	case errors.Is(err, remote.ErrUnreachable):
		r.Detail = "not reachable: " + cause.Error()
		r.Fix = notReached
	case ce != nil && ce.Kind == remote.Unknown:
		r.Detail = "no reply within " + c.Client.Timeout.String() + ", or the reply was lost"
		r.Fix = notReached
	case ce != nil && ce.Kind == remote.NoProgram:
		r.Detail = "rex-agents not found on " + name
		r.Fix = "put rex-agents on " + name + "'s login PATH, or set hosts." + name + ".program to its absolute path (guide section 4, step 4)"
	case errors.As(err, &needsName):
		r.Detail = name + " runs rex-agents 0.6.0 or older, which knows this machine only by its host.name"
		r.Fix = "set host.name here to the label " + name + " has for this machine, or upgrade rex-agents on " + name + " (guide section 8)"
	case ce != nil && ce.Kind == remote.NoReply:
		r.Detail = cause.Error() + "; its rex-agents may be too old"
		r.Fix = "upgrade rex-agents on " + name + " (guide section 8)"
	case err != nil:
		r.Detail = cause.Error()
	case remote.TryLater(reply):
		r.Detail = name + " could not read this machine's host id"
		r.Fix = "on " + name + ", run rex hosts check with its label for this machine"
	case remote.SenderRefused(reply):
		r.Detail = name + " does not know this machine"
		r.Fix = "on " + name + ", run rex hosts add LABEL ENDPOINT for this machine, under any label (guide section 4, step 5)"
	default:
		r.Detail = strings.TrimSpace(reply.Stderr)
	}
	return r
}
