package app

import (
	"context"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// Destination says which machine a -w or --host names.
type Destination struct {
	Config    config.Config
	Directory remote.Directory
}

// WhyNotMachine is why the @HOST a local query ended in names no machine.
type WhyNotMachine int

const (
	// NotAnAddress: the query has no such @HOST.
	NotAnAddress WhyNotMachine = iota
	// Reserved: the @HOST is the word that means this machine.
	Reserved
	// NotListed: the @HOST is in neither [hosts] nor rex's host list.
	NotListed
)

// Why is the reason t's trailing @HOST was not taken for a machine.
func (d Destination) Why(t core.Target) WhyNotMachine {
	switch {
	case t.Unknown == "":
		return NotAnAddress
	case backend.IsLocalHost(t.Unknown):
		return Reserved
	}
	return NotListed
}

// Hint is added to the error for a local pane that matched nothing, when t
// ended in an @HOST that names no machine.
func (d Destination) Hint(t core.Target) string {
	switch d.Why(t) {
	case NotAnAddress:
		return ""
	case Reserved:
		return fmt.Sprintf(" (%s; leave out @%s)", ReservedMessage(t.Unknown), t.Unknown)
	}
	return fmt.Sprintf(" (%s is not a known machine: not in [hosts] or in rex hosts list)", t.Unknown)
}

// ReservedMessage says why h, the word for this machine, names no other.
func ReservedMessage(h string) string { return h + " is reserved: it means this machine" }

// ListedForSSHAgent is whether ssh_agent.hosts has host, each entry a name or
// an id compared as a machine.
func (d Destination) ListedForSSHAgent(ctx context.Context, host remote.Machine) bool {
	return d.Directory.Lists(ctx, host, d.Config.SSHAgent.Hosts)
}
