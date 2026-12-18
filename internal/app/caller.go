package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Received is a command another machine sent, as this machine let it in.
type Received struct {
	// From is the sender under this machine's name for it, with its host id
	// only when that names one listed machine.
	From remote.Origin
	// Claimed is the name the sender gave for itself.
	Claimed string
}

// Caller is who a command runs for: the sender on another machine when it
// came through receive, else the pane it runs in, if any.
type Caller struct {
	Received *Received
	InPane   bool
	Pane     backend.PaneRef
	Label    string
}

// CallerOf is the caller: received when set, else b's own pane, labelled.
func CallerOf(ctx context.Context, b backend.Backend, received *Received) (Caller, error) {
	if received != nil {
		return Caller{Received: received}, nil
	}
	self, ok, err := b.Self(ctx)
	if err != nil || !ok {
		return Caller{}, err
	}
	// A listing that fails leaves the short id.
	panes, _ := b.ListPanes(ctx)
	label, _ := backend.LabelOf(panes, self)
	return Caller{InPane: true, Pane: self, Label: label}, nil
}

// Origin is the caller as a command forwarded from host names it.
func (c Caller) Origin(host string) remote.Origin {
	o := remote.Origin{Host: host}
	if c.InPane {
		o.Pane, o.Label = c.Pane.Pane, c.Label
	}
	return o
}

// Sender is who a message from the caller is from; ok is false for a caller
// outside a pane, here or on the other machine.
func (c Caller) Sender() (s store.Sender, ok bool) {
	if c.Received != nil {
		r := c.Received.From
		if r.Pane == "" {
			return store.Sender{}, false
		}
		return store.Sender{Pane: backend.PaneRef{Host: r.Host, Pane: r.Pane}, Label: r.Label, HostID: r.ID}, true
	}
	return store.Sender{Pane: c.Pane, Label: c.Label}, c.InPane
}

// By is who an entry the caller queues is from: the pane's label, "" outside
// a pane, or label@host for a caller on another machine.
func (c Caller) By(r core.Rules) string {
	if c.Received != nil {
		return core.SenderName(c.Received.From.Label, c.Received.From.Host, c.Received.From.ID, r)
	}
	return c.Label
}
