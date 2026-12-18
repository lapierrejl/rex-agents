// Package outbox sends mail to another machine, holding it when that machine
// cannot be reached, and retries what is held one round at a time. The rule is
// "Held mail" in docs/DESIGN-remote.md section 4.
package outbox

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Audit actions.
const (
	ActionHeld      = "mail_held"
	ActionDelivered = "mail_delivered"
	ActionRefused   = "mail_refused"
	ActionDropped   = "mail_dropped"
)

// Event is one audit line: what happened to a held message, and why.
type Event struct {
	Action string
	Mail   store.HeldMail
	Detail string
}

// Machines finds a held message's machine again: remote.Directory, or a fake
// in tests.
type Machines interface {
	// HostNamed is the machine this one calls name, as
	// remote.Directory.Machine finds it; found is false when none is.
	HostNamed(ctx context.Context, name string) (h remote.Dest, found bool, err error)
	// Whereabouts is where the machine with host id id is.
	Whereabouts(ctx context.Context, id string) (remote.Whereabouts, error)
}

type Outbox struct {
	Store    store.Outbox
	Peer     remote.Peer
	Machines Machines
	// Timeout bounds one attempt (remote.timeout); Keep is how long a message
	// is held before it is dropped (limits.outbox_keep).
	Timeout, Keep time.Duration
	Clock         clock.Clock
	// Mail and Backend send the give-up notice to the sender's pane.
	Audit   func(context.Context, Event)
	Mail    store.MailStore
	Backend backend.Backend
	Rules   core.Rules
}

// FromConfig is an Outbox with the timings and limits of cfg; the caller sets
// the rest.
func FromConfig(cfg config.Config) Outbox {
	return Outbox{Timeout: cfg.Remote.Timeout.Std(), Keep: cfg.Limits.OutboxKeep.Std(), Rules: cfg.Rules()}
}

// Outcome is a Send's result: the reply, Held with the reason it was held, or
// the Peer's error for a call that was neither answered nor held.
type Outcome struct {
	Reply  remote.Reply
	Err    error
	Held   bool
	Reason string
	// Until is when a held message is given up.
	Until time.Time
	// For is the file a held message is kept in.
	For store.HeldFor
}

// Send calls to once, unless earlier mail for it is held, and holds m if the
// call reached nothing, its outcome is unknown or the other machine asked
// for it later: under to's host id when the call checks one, else under its
// name. An error is the outbox's own: it could not be read, or is full. An
// empty m.ID is given a new one, the key the other machine drops a repeat by.
// m.Subject and m.Body must already be within the limits: a held message is
// never checked again.
func (o *Outbox) Send(ctx context.Context, to remote.Dest, m store.HeldMail) (Outcome, error) {
	m.Host = to.Name
	if m.ID == "" {
		m.ID = rand.Text()
	}
	held, err := o.Store.Held(ctx)
	if err != nil {
		return Outcome{}, err
	}
	m.For = holdIn(to, held)
	if reason, wait := o.behind(ctx, m.For, held); wait {
		return o.hold(ctx, m, reason)
	}
	reply, err := o.call(ctx, to, m)
	if err == nil {
		return Outcome{Reply: reply}, nil
	}
	if !retryable(err) || ctx.Err() != nil {
		return Outcome{Err: err}, nil
	}
	o.tried(&m, err)
	out, err := o.hold(ctx, m, m.LastError)
	if err != nil && m.Unknown {
		return out, &NotHeldError{err}
	}
	return out, err
}

// NotHeldError is a message whose call may have delivered it, but that could
// not be held to be tried again.
type NotHeldError struct{ Err error }

func (e *NotHeldError) Error() string {
	return "the message may have been delivered, and was not held: " + e.Err.Error()
}

func (e *NotHeldError) Unwrap() error { return e.Err }

func (o *Outbox) hold(ctx context.Context, m store.HeldMail, reason string) (Outcome, error) {
	if m.HeldAt.IsZero() {
		m.HeldAt = o.Clock.Now()
	}
	if err := o.Store.Hold(ctx, m); err != nil {
		return Outcome{}, err
	}
	o.audit(ctx, ActionHeld, m, reason)
	return Outcome{Held: true, Reason: reason, Until: m.HeldAt.Add(o.Keep), For: m.For}, nil
}

// Held are the files with mail held in them.
func (o *Outbox) Held(ctx context.Context) ([]store.HeldFor, error) {
	all, err := o.Store.Held(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.HeldFor, 0, len(all))
	for f := range all {
		out = append(out, f)
	}
	return out, nil
}

// RoundResult is what a Round left: the messages still held in its file, and
// whether the machine answered.
type RoundResult struct {
	Left    int
	Outcome RoundOutcome
}

// RoundOutcome is how a machine took a round.
type RoundOutcome int

const (
	// Answered: it delivered or refused at least one message.
	Answered RoundOutcome = iota + 1
	// Unanswered: no call reached it, or none was answered.
	Unanswered
	// Waited: the round only waited behind earlier mail, and called nothing.
	Waited
)

// Round tries the mail held in f, oldest first, until one finds the machine
// unreachable or its outcome unknown, after waiting, for mail held by id,
// behind any held under a name that means the same machine now. A message
// held longer than Keep is dropped without a call. A give-up whose notice
// could not be sent stays held, and a later round tells the sender without
// calling the machine again; the notice's error comes back beside the result.
func (o *Outbox) Round(ctx context.Context, f store.HeldFor) (RoundResult, error) {
	all, err := o.Store.Held(ctx)
	if err != nil {
		return RoundResult{Outcome: Unanswered}, err
	}
	if o.waitsForNamed(ctx, f, all) {
		return RoundResult{Left: len(all[f]), Outcome: Waited}, nil
	}
	r := &round{o: o, left: len(all[f]), decision: o.decide(ctx, f)}
	for _, m := range all[f] {
		more, err := r.message(ctx, m)
		if err != nil || !more {
			return r.result(), err
		}
	}
	return r.result(), errors.Join(r.notices...)
}

// round is what one Round has found so far, and what it does with each
// message.
type round struct {
	o        *Outbox
	decision decision
	answered bool
	left     int
	notices  []error
}

func (r *round) result() RoundResult {
	if r.answered {
		return RoundResult{Left: r.left, Outcome: Answered}
	}
	return RoundResult{Left: r.left, Outcome: Unanswered}
}

// message deals with one held message: a give-up whose notice is still to be
// sent, one held too long, then what the round's decision says: keep it, give
// it up, or an attempt. more reports whether the round goes on to the next
// message.
func (r *round) message(ctx context.Context, m store.HeldMail) (more bool, err error) {
	switch {
	case m.GaveUp != "":
		return true, r.giveUp(ctx, m, m.GaveUp)
	case r.o.Clock.Now().Sub(m.HeldAt) > r.o.Keep:
		return true, r.giveUp(ctx, m, ActionDropped)
	case r.decision.action == keep:
		return false, nil
	case r.decision.action == giveUp:
		m.LastError = r.decision.why
		return true, r.giveUp(ctx, m, ActionRefused)
	}
	reply, err := r.send(ctx, m)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return r.outcome(ctx, m, reply, err)
}

// send calls the machine m is held for, as the round's decision says.
func (r *round) send(ctx context.Context, m store.HeldMail) (remote.Reply, error) {
	if r.decision.action == sendTo {
		return r.o.call(ctx, r.decision.to, m)
	}
	return r.o.callNamed(ctx, m)
}

// outcome acts on what one attempt to send m gave: delivered, refused, or to
// be tried again, which ends the round.
func (r *round) outcome(ctx context.Context, m store.HeldMail, reply remote.Reply, err error) (more bool, _ error) {
	switch {
	case err == nil && reply.Exit == 0:
		r.answered = true
		if err := r.o.Store.Remove(ctx, m.For, m.ID); err != nil {
			return false, err
		}
		r.left--
		r.o.audit(ctx, ActionDelivered, m, "")
		return true, nil
	case err == nil:
		r.answered = true
		m.LastError = refusal(reply)
		return true, r.giveUp(ctx, m, ActionRefused)
	case retryable(err):
		r.o.tried(&m, err)
		return false, r.o.Store.Update(ctx, m)
	default:
		r.answered = true
		m.LastError = err.Error()
		return true, r.giveUp(ctx, m, ActionRefused)
	}
}

// giveUp gives m up, counting what it left held and any notice that failed.
func (r *round) giveUp(ctx context.Context, m store.HeldMail, action string) error {
	notice, gone, err := r.o.giveUp(ctx, m, action)
	r.notices = append(r.notices, notice)
	if gone {
		r.left--
	}
	return err
}

// callNamed calls the machine held mail m is for, found by the name it was
// addressed by, which may be a full host id.
func (o *Outbox) callNamed(ctx context.Context, m store.HeldMail) (remote.Reply, error) {
	to, ok, err := o.Machines.HostNamed(ctx, m.Host)
	switch {
	case errors.Is(err, remote.ErrThisMachine):
		// Not another machine: no try will reach one.
		return remote.Reply{}, fmt.Errorf("%s is this machine", m.Host)
	case nameLost(err):
		return remote.Reply{}, err
	case err != nil:
		// Reading rex's host list failed here: try again later.
		return remote.Reply{}, fmt.Errorf("%w: looking up %s: %v", remote.ErrUnreachable, m.Host, err)
	case !ok:
		return remote.Reply{}, fmt.Errorf("%s is not in [hosts] or in rex hosts list", m.Host)
	}
	return o.call(ctx, to, m)
}

// call runs m's send-agent-message on to, within Timeout. A refusal that
// asks to be tried again later is a laterError.
func (o *Outbox) call(ctx context.Context, to remote.Dest, m store.HeldMail) (remote.Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	from := m.From
	from.MessageID = m.ID
	reply, err := o.Peer.Call(ctx, to, from, Argv(m))
	switch {
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return reply, remote.ErrUnknownOutcome
	case err == nil && remote.TryLater(reply):
		return reply, &laterError{reply}
	}
	return reply, err
}

// laterError is the other machine refusing a message until it can read this
// machine's host id: nothing ran there, so the message is kept.
type laterError struct{ reply remote.Reply }

func (e *laterError) Error() string { return refusal(e.reply) }

// Argv is the send-agent-message command line run on m.Host.
func Argv(m store.HeldMail) []string {
	argv := []string{"send-agent-message", "--subject=" + m.Subject, "--window=" + m.Target}
	if strings.HasPrefix(m.Body, "-") {
		argv = append(argv, "--")
	}
	return append(argv, m.Body)
}

func retryable(err error) bool {
	var later *laterError
	return errors.Is(err, remote.ErrUnreachable) || errors.Is(err, remote.ErrUnknownOutcome) || errors.As(err, &later)
}

// tried records a failed attempt on m.
func (o *Outbox) tried(m *store.HeldMail, err error) {
	m.Attempts++
	m.LastTry = o.Clock.Now()
	m.LastError = err.Error()
	if errors.Is(err, remote.ErrUnknownOutcome) {
		m.Unknown = true
	}
}

func refusal(r remote.Reply) string {
	if msg := strings.TrimSpace(r.Stderr); msg != "" {
		return fmt.Sprintf("exit %d: %s", r.Exit, msg)
	}
	return fmt.Sprintf("exit %d", r.Exit)
}

// giveUp tells m's sender why it was given up, then removes and audits it.
// The notice goes first, so a failed one leaves m held, marked with action,
// for a later round to send: notice is that failure, gone whether m left the
// outbox, err the store's.
func (o *Outbox) giveUp(ctx context.Context, m store.HeldMail, action string) (notice error, gone bool, err error) {
	why := m.LastError
	if action == ActionDropped {
		why = fmt.Sprintf("held longer than limits.outbox_keep (%s)", o.Keep)
	}
	// A watcher that is stopping still finishes the notice for a message it
	// is about to remove.
	if notice := o.notify(context.WithoutCancel(ctx), m, why); notice != nil {
		m.GaveUp = action
		return notice, false, o.Store.Update(ctx, m)
	}
	if err := o.Store.Remove(ctx, m.For, m.ID); err != nil {
		return nil, false, err
	}
	o.audit(ctx, action, m, why)
	return nil, true, nil
}

func (o *Outbox) audit(ctx context.Context, action string, m store.HeldMail, detail string) {
	o.Audit(context.WithoutCancel(ctx), Event{action, m, detail})
}

// notify mails the sender's pane on this machine, from PANE@HOST as
// addressed. Stall mail has no sender to tell, and a pane that is gone gets
// nothing.
func (o *Outbox) notify(ctx context.Context, m store.HeldMail, why string) error {
	if m.Stall || m.From.Pane == "" {
		return nil
	}
	to, err := o.Backend.Resolve(ctx, m.From.Pane)
	if errors.Is(err, backend.ErrNoPane) {
		return nil
	}
	if err != nil {
		return err
	}
	subject, body := Notice(m, why, o.Rules)
	id, _ := m.For.ID()
	_, err = o.Mail.Send(ctx, to, store.Message{
		From:    store.Sender{Pane: backend.PaneRef{Host: m.Host, Pane: m.Target}, Label: m.Target, HostID: id},
		Subject: subject, Body: body, SentAt: o.Clock.Now(),
	})
	if errors.Is(err, store.ErrUndeliverable) {
		return nil
	}
	return err
}

// Notice is the give-up mail's subject and body, each cut to its limit.
func Notice(m store.HeldMail, why string, r core.Rules) (subject, body string) {
	subject = cut("undelivered: "+m.Subject, r.MailSubjectBytes)
	var b strings.Builder
	fmt.Fprintf(&b, "Your message to %s@%s was not delivered: %s.\n", m.Target, m.Host, why)
	fmt.Fprintf(&b, "Held since %s; %d attempt(s); last error: %s\n", m.HeldAt.Format(time.RFC3339), m.Attempts, orNone(m.LastError))
	if m.Unknown {
		b.WriteString("It may have been delivered: an attempt's outcome was unknown, so an earlier try may have stored it.\n")
	}
	b.WriteString("--- original message ---\n")
	b.WriteString(m.Body)
	return subject, cut(b.String(), r.MailBodyBytes)
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// cut is the longest prefix of s within n bytes that splits no character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
