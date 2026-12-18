package remote

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// Call is one call a Fake received.
type Call struct {
	To   Dest
	From Origin
	Argv []string
}

// Fake is a Peer and Hosts for tests. Answer replies to each call; nil
// replies exit 0 with no output. Listed returns Listing, or LabelsErr when it
// is set; Identify returns IDs by server, "" being this machine's own.
type Fake struct {
	Answer func(Call) (Reply, error)
	// HostLabels are listed with no endpoints; Listing is used as it is when set.
	HostLabels []string
	Listing    []ListedHost
	LabelsErr  error
	// IDs is what Identify gives by server; a server not in it, and the ones in
	// NoAnswer, give an error.
	IDs      map[string]backend.ServerID
	NoAnswer map[string]error

	mu            sync.Mutex
	calls         []Call
	labelsCalls   int
	identifyCalls []string
}

var (
	_ Peer  = (*Fake)(nil)
	_ Hosts = (*Fake)(nil)
)

func (f *Fake) Call(_ context.Context, to Dest, from Origin, argv []string) (Reply, error) {
	c := Call{To: to, From: from, Argv: append([]string(nil), argv...)}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	if f.Answer == nil {
		return Reply{}, nil
	}
	return f.Answer(c)
}

// Calls are the calls received so far, oldest first.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

func (f *Fake) Listed(context.Context) ([]ListedHost, error) {
	f.mu.Lock()
	f.labelsCalls++
	f.mu.Unlock()
	if f.LabelsErr != nil {
		return nil, f.LabelsErr
	}
	if f.Listing != nil {
		return append([]ListedHost(nil), f.Listing...), nil
	}
	out := make([]ListedHost, len(f.HostLabels))
	for i, l := range f.HostLabels {
		out[i] = ListedHost{Label: l}
	}
	return out, nil
}

func (f *Fake) Identify(_ context.Context, server string) (backend.ServerID, error) {
	f.mu.Lock()
	f.identifyCalls = append(f.identifyCalls, server)
	f.mu.Unlock()
	if err := f.NoAnswer[server]; err != nil {
		return backend.ServerID{}, err
	}
	id, ok := f.IDs[server]
	if !ok && server != "" {
		return backend.ServerID{}, fmt.Errorf("no answer from %s", server)
	}
	return id, nil
}

// Identified are the servers Identify was asked, in order.
func (f *Fake) Identified() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.identifyCalls...)
}

// LabelsCalls is how many times Listed was called.
func (f *Fake) LabelsCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.labelsCalls
}

// MemoryRoutes is a Routes kept in memory.
type MemoryRoutes struct {
	mu       sync.Mutex
	machines []CachedMachine
	Saves    int
}

var _ Routes = (*MemoryRoutes)(nil)

func (m *MemoryRoutes) Load(context.Context) ([]CachedMachine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]CachedMachine(nil), m.machines...), nil
}

func (m *MemoryRoutes) Save(_ context.Context, machines []CachedMachine) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.machines = append([]CachedMachine(nil), machines...)
	m.Saves++
	return nil
}

// FakeSSHAgent is an SSHAgent for tests. Session answers SessionID or
// SessionErr, or ErrOtherMachine when HostID is set and is not the ID it is
// given; Forwarded answers IsForwarded, and Forward Exit; Asked records each
// Session and Forward call.
type FakeSSHAgent struct {
	SessionID   string
	SessionErr  error
	HostID      string
	IsForwarded bool
	Exit        int
	Asked       []string
}

var _ SSHAgent = (*FakeSSHAgent)(nil)

func (f *FakeSSHAgent) Session(_ context.Context, to Dest, pane string) (string, error) {
	f.Asked = append(f.Asked, fmt.Sprintf("session %s %q", to.Server, pane))
	if f.HostID != "" && to.Check == CheckID && to.ID != f.HostID {
		return "", ErrOtherMachine
	}
	return f.SessionID, f.SessionErr
}

func (f *FakeSSHAgent) Forwarded(context.Context, Dest, string) (bool, error) {
	return f.IsForwarded, nil
}

func (f *FakeSSHAgent) Forward(to Dest, session, agent string, _ io.Reader, _, _ io.Writer) (int, error) {
	f.Asked = append(f.Asked, fmt.Sprintf("forward %s %s %q", to.Server, session, agent))
	return f.Exit, nil
}
