package remote

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// SenderID gives every call this machine's own host id, so the other machine
// knows it by its id whatever label it has there. A call that an older
// rex-agents refuses for that flag is sent once more without it, when this
// machine has a name to go by instead. A machine with no id calls by its name
// alone, and with no name either makes no call. While its id cannot be read,
// no call is made: one by name alone could be refused for good where this
// machine is listed under another label.
type SenderID struct {
	Next  Peer
	Hosts Hosts
}

var _ Peer = SenderID{}

// ErrNoIdentity is a call this machine cannot say it sent: it has no host id
// and no host.name. It is not made.
var ErrNoIdentity = errors.New("this machine has no Rex host id and no host.name")

// NeedsNameError is Host running a rex-agents that predates --from-id, which
// knows a sender only by its host.name, while this machine has none.
type NeedsNameError struct{ Host string }

func (e *NeedsNameError) Error() string {
	return e.Host + " runs an older rex-agents, which needs this machine's host.name"
}

func (s SenderID) Call(ctx context.Context, to Dest, from Origin, argv []string) (Reply, error) {
	id, err := ownID(ctx, s.Hosts)
	if err != nil {
		return Reply{}, fmt.Errorf("%w: this machine's own host id could not be read: %v", ErrUnreachable, err)
	}
	from.ID = id
	if from.ID == "" && from.Host == "" {
		return Reply{}, ErrNoIdentity
	}
	reply, err := s.Next.Call(ctx, to, from, argv)
	switch {
	case err != nil || from.ID == "" || !refusedFlag(reply):
		return reply, err
	case from.Host == "":
		return reply, &NeedsNameError{Host: to.Name}
	}
	from.ID = ""
	return s.Next.Call(ctx, to, from, argv)
}

// refusedFlag reports whether reply is a receive that predates --from-id
// refusing it, before it ran anything.
func refusedFlag(reply Reply) bool {
	return reply.Exit == ExitFailed && strings.TrimSpace(reply.Stderr) == "rex-agents: receive: unknown flag: --from-id"
}
