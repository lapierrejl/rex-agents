package app

import (
	"context"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// ElsewhereError is a mailbox on another machine, which is read there.
type ElsewhereError struct{ Host string }

func (e *ElsewhereError) Error() string {
	return "a mailbox is read on its own machine: run read-agent-messages on " + e.Host
}

// Inbox reads the mail of a pane on this machine.
type Inbox struct {
	Locator Locator
	Mail    store.MailStore
	Clock   clock.Clock
}

// Mailbox is the pane whose mail window names: a pane here, or the caller's
// own when window names none. It fails with a *PaneError, an *ElsewhereError
// or ErrNotInPane.
func (i Inbox) Mailbox(ctx context.Context, window string) (backend.PaneRef, error) {
	t, _, err := i.Locator.Destination.Directory.Target(ctx, window)
	switch {
	case err != nil:
		return backend.PaneRef{}, &PaneError{err}
	case t.Host != "":
		return backend.PaneRef{}, &ElsewhereError{t.Host}
	case t.Query == "":
		c, err := CallerOf(ctx, i.Locator.Local, nil)
		if err != nil {
			return backend.PaneRef{}, err
		}
		if !c.InPane {
			return backend.PaneRef{}, ErrNotInPane
		}
		return c.Pane, nil
	}
	l, err := i.Locator.Find(ctx, Located{Route: PaneHere, Target: t, Query: t.Query})
	if err != nil {
		return backend.PaneRef{}, &PaneError{err}
	}
	return l.Ref, nil
}

// Read hands show the unread messages of pane, each sender named as this
// machine names it now, and the time read. They are marked read only if show
// succeeds, so a message that was not shown stays unread.
func (i Inbox) Read(ctx context.Context, pane backend.PaneRef, show func([]store.Message, time.Time) error) error {
	msgs, err := i.Mail.Unread(ctx, pane)
	if err != nil {
		return err
	}
	shown := ShownSenders(msgs, func(ids []string) map[string]string { return i.Locator.Destination.Directory.Names(ctx, ids) })
	now := i.Clock.Now()
	if err := show(shown, now); err != nil || len(msgs) == 0 {
		return err
	}
	ids := make([]uint64, len(msgs))
	for n, m := range msgs {
		ids[n] = m.ID
	}
	return i.Mail.MarkRead(ctx, pane, ids, now)
}
