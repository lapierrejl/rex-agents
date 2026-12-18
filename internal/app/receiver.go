package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

// receivable are the commands another machine may run here. A mailbox is read
// on its own machine, so read-agent-messages is not one of them.
var receivable = map[string]bool{
	"send-agent-message": true, "queue": true, "start-agent": true, "list-agents": true,
	"wait-for": true, "peek-prompt": true, "peek-input": true, "capture-pane": true,
	"respond": true, "interrupt": true, "close-window": true,
}

// Receiver decides whether this machine runs a command another machine sent.
type Receiver struct {
	Directory remote.Directory
}

// Admit decides whether the sender from, as it describes itself, may run
// commands here, and is the command as this machine knows its sender. It
// fails with remote.Directory.Sender's errors.
func (r Receiver) Admit(ctx context.Context, from remote.Origin) (Received, error) {
	m, err := r.Directory.Sender(ctx, remote.Claim{Name: from.Host, ID: from.ID})
	if err != nil {
		return Received{}, err
	}
	claimed := from.Host
	from.Host, from.ID = m.Name, m.ID
	return Received{From: from, Claimed: claimed}, nil
}

// Receivable reports whether another machine may run command here.
func (Receiver) Receivable(command string) bool { return receivable[command] }
