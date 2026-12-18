package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

var (
	// ErrNoSender is a caller outside a pane, here or on the machine the
	// command came from, which a message cannot be from.
	ErrNoSender = errors.New("the caller is not in a Rex pane")
)

// PaneError is a -w that names no pane here, or more than one.
type PaneError struct{ Err error }

func (e *PaneError) Error() string { return e.Err.Error() }
func (e *PaneError) Unwrap() error { return e.Err }

// Letter is a message as its sender wrote it.
type Letter struct{ Subject, Body string }

// Mailer leaves a message in a pane's mailbox here, or sends it through the
// outbox to a pane on another machine.
type Mailer struct {
	Rules   core.Rules
	Locator Locator
	Mail    store.MailStore
	Outbox  *outbox.Outbox
	Clock   clock.Clock
}

// Check fails when l is past the mail limits. It runs before l is sent
// anywhere, here or to another machine.
func (m Mailer) Check(l Letter) error {
	return errors.Join(core.ValidateSubject(l.Subject, m.Rules), core.ValidateBody(l.Body, m.Rules))
}

// Send leaves l from the caller in the mailbox of the pane t names here, and
// returns that pane and the message's id. It fails with
// ErrNoSender, a *PaneError or the store's error, which is
// store.ErrUndeliverable for a closed mailbox.
func (m Mailer) Send(ctx context.Context, from Caller, t core.Target, l Letter) (backend.PaneRef, uint64, error) {
	sender, ok := from.Sender()
	if !ok {
		return backend.PaneRef{}, 0, ErrNoSender
	}
	to, err := m.pane(ctx, t)
	if err != nil {
		return backend.PaneRef{}, 0, err
	}
	msg := store.Message{From: sender, Subject: l.Subject, Body: l.Body, SentAt: m.Clock.Now()}
	if r := from.Received; r != nil {
		msg.OriginID, msg.From.Claimed = r.From.MessageID, r.Claimed
	}
	id, err := m.Mail.Send(ctx, to, msg)
	return to, id, err
}

// pane is the pane t names here. A pane that matched nothing is undeliverable,
// unless t ended in an @HOST that names no machine, which the error then says.
func (m Mailer) pane(ctx context.Context, t core.Target) (backend.PaneRef, error) {
	got, err := m.Locator.Find(ctx, Located{Route: PaneHere, Target: t, Query: t.Query})
	switch {
	case err == nil:
		return got.Ref, nil
	case errors.Is(err, backend.ErrNoPane) && m.Locator.Destination.Why(t) == NotAnAddress:
		return backend.PaneRef{}, &PaneError{fmt.Errorf("%w: no pane matches %q", store.ErrUndeliverable, t.Query)}
	}
	return backend.PaneRef{}, &PaneError{err}
}

// Forward sends l from from to pane on to, through the outbox, which holds
// it when to cannot be reached. A call that was neither answered nor held
// fails with remote.Classify's error; the outbox's own errors are returned as
// they are.
func (m Mailer) Forward(ctx context.Context, to remote.Dest, pane string, from remote.Origin, l Letter) (outbox.Outcome, error) {
	out, err := m.Outbox.Send(ctx, to, store.HeldMail{
		Target: pane, From: from, Subject: l.Subject, Body: l.Body,
	})
	switch {
	case err != nil:
		return out, err
	case out.Err != nil:
		return out, remote.Classify(ctx, ctx, to.Name, out.Err)
	}
	return out, nil
}

// ShownSenders is msgs with each sender from a machine known by id shown by
// the name names gives for that id now; names is asked only when there is
// such mail. A sender whose id names does not give keeps the name stored.
func ShownSenders(msgs []store.Message, names func(ids []string) map[string]string) []store.Message {
	return core.Renamed(msgs, func(m store.Message) string { return m.From.HostID },
		func(m store.Message, n string) store.Message { m.From.Pane.Host = n; return m }, names)
}
