package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// StartLine is what start-agent's command line asks to start: Harness, with
// the flags the words after -- give, or the configured ones without --.
type StartLine struct {
	Harness string
	Flags   AgentFlags
}

// AgentFlags are the flags an agent starts with: ConfiguredFlags or
// GivenFlags.
type AgentFlags interface {
	argv(ad *agent.Adapter) []string
}

// ConfiguredFlags starts the agent with the flags its config gives.
type ConfiguredFlags struct{}

func (ConfiguredFlags) argv(ad *agent.Adapter) []string { return ad.Argv() }

// GivenFlags are the words after --, in place of the configured flags; none
// starts the agent with no flags.
type GivenFlags []string

func (f GivenFlags) argv(ad *agent.Adapter) []string { return ad.ArgvWith(f) }

// ParseStartLine reads start-agent's arguments, args, all of them, and dash,
// the index in args where the flags after -- begin or -1.
func ParseStartLine(args []string, dash int) (StartLine, error) {
	var flags AgentFlags = ConfiguredFlags{}
	if dash >= 0 {
		args, flags = args[:dash], GivenFlags(args[dash:])
	}
	if len(args) != 1 {
		return StartLine{}, errors.New("start-agent takes one HARNESS before --")
	}
	return StartLine{Harness: args[0], Flags: flags}, nil
}

// StartRoute is where a start-agent runs.
type StartRoute int

const (
	// StartHere starts the agent on this machine.
	StartHere StartRoute = iota
	// StartForward runs start-agent on another machine.
	StartForward
	// StartLend does so and lends that machine this one's SSH agent.
	StartLend
)

// RouteStart decides where start-agent runs: on host when it names another
// machine, which needs a session there, else here. The refusal of a start
// with no session lists the labels sessions reads from host, unless it
// fails. Lending the SSH agent is the --forward-ssh-agent flag when given,
// else whether listed says ssh_agent.hosts has host; it needs another
// machine.
func RouteStart(host remote.Machine, session string, lend LendFlag, listed func() bool, sessions func() ([]string, error)) (StartRoute, error) {
	if host.Self {
		if lend != LendUnset {
			return StartHere, errors.New("--forward-ssh-agent needs --host, another machine")
		}
		return StartHere, nil
	}
	if session == "" {
		return StartHere, noSession(host, sessions)
	}
	if LendsSSHAgent(listed, lend) {
		return StartLend, nil
	}
	return StartForward, nil
}

func noSession(host remote.Machine, sessions func() ([]string, error)) error {
	err := fmt.Errorf("start-agent on another machine needs --session, a session on %s", host.Called())
	labels, listErr := sessions()
	if listErr != nil {
		return err
	}
	if len(labels) == 0 {
		return fmt.Errorf("%w; it has no sessions", err)
	}
	return fmt.Errorf("%w; its sessions are: %s", err, strings.Join(labels, ", "))
}

// SessionLabels reads the labels of another machine's sessions through its
// Rex.
type SessionLabels struct {
	Servers   backend.Servers
	Directory remote.Directory
}

// On is the labels of host's sessions, sorted.
func (l SessionLabels) On(ctx context.Context, host remote.Machine) ([]string, error) {
	to, err := host.Dest()
	if err != nil {
		return nil, err
	}
	var sessions []backend.Session
	err = remote.Reach{Directory: l.Directory}.Try(ctx, to, func(d remote.Dest) error {
		sessions, err = l.Servers.Server(d.Server).Sessions(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	labels := make([]string, len(sessions))
	for i, s := range sessions {
		labels[i] = s.Label
	}
	slices.Sort(labels)
	return labels, nil
}
