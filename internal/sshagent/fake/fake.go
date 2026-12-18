// Package fake is a Keeper and an Answerer for tests.
package fake

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent"
)

// Keeper answers Up with IsUp or UpErr and Start with Where or StartErr, and
// records each call in Asked.
type Keeper struct {
	IsUp            bool
	UpErr, StartErr error
	Where           string
	Asked           []string
}

var _ sshagent.Keeper = (*Keeper)(nil)

func (k *Keeper) Up(_ context.Context, to remote.Dest, session string) (bool, error) {
	k.Asked = append(k.Asked, "up "+to.Server+" "+session)
	return k.IsUp, k.UpErr
}

func (k *Keeper) Start(_ context.Context, to remote.Dest, pane string) (string, error) {
	k.Asked = append(k.Asked, "start "+to.Name+" "+pane)
	return k.Where, k.StartErr
}

// Answerer answers every socket with Err.
type Answerer struct {
	Err error
}

var _ sshagent.Answerer = (*Answerer)(nil)

func (a *Answerer) Answer(context.Context, string) error {
	return a.Err
}
