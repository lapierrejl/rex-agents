// Package deliver carries out core's decisions against a backend and the
// stores: re-read, check, type, mark. The watcher calls it on every status
// event, mail or queue change, and recheck time.
package deliver

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Hints are what an adapter reads off the screen.
type Hints struct{ Draft, Generic bool }

// Typed is one audit line: what was typed and the state read just before.
// Submitted is false when Enter was held back because the pane was no longer
// typable after the submit delay.
type Typed struct {
	Pane      backend.PaneRef
	Kind      core.TypingKind
	EntryID   string
	State     core.State
	Text      string
	Submitted bool
}

// Gated is one audit line for a prompt-gate verdict on a delivering or
// stalled entry, or for a stall mail to another machine that was not sent:
// Verdict is one of the Verdict constants, and State is the effective state
// the gate read.
type Gated struct {
	Pane    backend.PaneRef
	Verdict string
	EntryID string
	State   core.State
}

const (
	VerdictTaken     = "taken"
	VerdictStalled   = "stalled"
	VerdictUnstalled = "unstalled"
	// A stall mail for another machine that was not sent: its By names no
	// pane, or the other machine refused it. It is not tried again; one that
	// could not reach the machine is held in the outbox instead.
	VerdictMailSkipped = "stall_mail_skipped"
	VerdictMailFailed  = "stall_mail_failed"
)

// Submit presses Enter after text is typed. Delay is the adapter's
// SubmitDelay: Rex reads an Enter that follows a paste at once as part of the
// paste. ScreenBlocked is the adapter's read of a trust or login screen: a
// second check on top of the status, which already keeps a pane with no record
// (unknown) or a blocked one from being typable. Enter is pressed only if the
// pane is still typable and ScreenBlocked is false.
type Submit struct {
	Delay         func(context.Context, backend.PaneRef) (time.Duration, error)
	ScreenBlocked func(context.Context, backend.PaneRef) (bool, error)
}

// Machines is what the deliverer knows of other machines: remote.Directory,
// or a fake in tests.
type Machines interface {
	// QueuedBy is where a queue entry's By points, and the machine it names
	// when that is another.
	QueuedBy(ctx context.Context, by string) (core.Target, remote.Dest, error)
	// Whereabouts is where the machine with the host id id is now.
	Whereabouts(ctx context.Context, id string) (remote.Whereabouts, error)
	// OwnID is this machine's own host id, "" when its server gives none.
	OwnID(ctx context.Context) (string, error)
	// Names is this machine's name now for each machine with one of ids that
	// it can name.
	Names(ctx context.Context, ids []string) map[string]string
}

type Deliverer struct {
	Backend backend.Backend
	Mail    store.MailStore
	Queue   store.QueueStore
	Marks   store.MarkStore
	Clock   clock.Clock
	Rules   core.Rules
	// Outbox mails a stalled entry's queuer on another machine, holding the
	// mail while that machine cannot be reached. Self is this machine's
	// host.name, "" when it has none. Machines finds the other machines.
	Outbox   *outbox.Outbox
	Self     string
	Machines Machines

	// Hints reads the screen of a pane reporting the given record.
	Hints  func(context.Context, backend.PaneRef, *backend.StatusRecord) (Hints, error)
	Submit Submit
	// Audit gets the context of the typing with its cancellation removed: a
	// typing that happened is always recorded.
	Audit func(context.Context, Typed)
	// AuditGate is called after each gate verdict is stored, with the same
	// context rule as Audit.
	AuditGate func(context.Context, Gated)
	// Logf receives a failure that Recover must not return.
	Logf func(string, ...any)

	mu   sync.Mutex
	seen map[backend.PaneKey]seen
}

// seen is a pane's status history. Reads and events are kept apart: each
// source is compared with its own last record, and changedAt keeps the newest
// change from either.
type seen struct {
	state, kind string
	since       time.Time
	// event is the state of the last event record; hasEvent is false before
	// the first and after a reconnect, when the next is compared with the
	// latest read instead.
	event     string
	hasEvent  bool
	changedAt time.Time
}

// snapshot reads the pane's status. Since moves when the state or kind
// changes, and to the read's UpdatedAt while a change only events saw is
// later; a record repeated in the same state otherwise leaves it, so does not
// restart the rest.
// A pane's first read counts as a change at its UpdatedAt, as Since does: a
// watcher that restarts must still see a turn that ended while it was down.
func (d *Deliverer) snapshot(ctx context.Context, p backend.PaneRef) (core.Snapshot, error) {
	s, _, err := d.read(ctx, p)
	return s, err
}

// read is snapshot with the record it read.
func (d *Deliverer) read(ctx context.Context, p backend.PaneRef) (core.Snapshot, *backend.StatusRecord, error) {
	rec, err := d.Backend.Status(ctx, p)
	if err != nil {
		return core.Snapshot{}, nil, err
	}
	// Foreground is a call to Rex: make it before taking the lock, so one slow
	// pane never holds up the others.
	var pid int
	if rec != nil {
		if pid, _, err = d.Backend.Foreground(ctx, p); err != nil {
			return core.Snapshot{}, nil, err
		}
	}
	marks, err := d.Marks.Get(ctx, p)
	if err != nil {
		return core.Snapshot{}, nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if rec == nil {
		delete(d.seen, p.Key())
		return core.Snapshot{State: core.Unknown}, nil, nil
	}
	if d.seen == nil {
		d.seen = map[backend.PaneKey]seen{}
	}
	s, ok := d.seen[p.Key()]
	if !ok || s.state != rec.State {
		s.changedAt = core.Later(s.changedAt, rec.UpdatedAt)
	}
	if !ok || s.state != rec.State || s.kind != rec.Kind {
		s.state, s.kind, s.since = rec.State, rec.Kind, rec.UpdatedAt
	}
	if s.changedAt.After(s.since) {
		s.since = rec.UpdatedAt
	}
	d.seen[p.Key()] = s
	return d.Rules.WithTurnHooks(core.Snapshot{
		State: core.State(rec.State), Kind: rec.Kind,
		Since: s.since, UpdatedAt: rec.UpdatedAt, ChangedAt: s.changedAt,
		OwnerMatches: rec.OwnedBy(pid),
	}, marks), rec, nil
}

// Observe takes the record a status event carries, so a turn that starts and
// ends between two Status reads is still seen. Child records are left to
// Status, which picks among a pane's records; a pane no read has shown, or one
// closed since, is left alone.
func (d *Deliverer) Observe(p backend.PaneRef, rec *backend.StatusRecord) {
	if rec == nil || rec.ID != "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.seen[p.Key()]
	if !ok {
		return
	}
	prev := s.state
	if s.hasEvent {
		prev = s.event
	}
	if prev != rec.State {
		s.changedAt = core.Later(s.changedAt, rec.UpdatedAt)
	}
	s.event, s.hasEvent = rec.State, true
	d.seen[p.Key()] = s
}

// ForgetEvents makes each pane's next event compare with its latest read: a
// stream that ended may have lost events, so its last one says nothing.
func (d *Deliverer) ForgetEvents() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, s := range d.seen {
		s.hasEvent = false
		d.seen[k] = s
	}
}

func (d *Deliverer) view(ctx context.Context, p backend.PaneRef) (core.PaneView, error) {
	var v core.PaneView
	var rec *backend.StatusRecord
	var err error
	if v.Status, rec, err = d.read(ctx, p); err != nil {
		return v, err
	}
	if v.Queue, err = d.Queue.List(ctx, p); err != nil {
		return v, err
	}
	if v.Mail, err = d.Mail.Summary(ctx, p); err != nil {
		return v, err
	}
	if v.Marks, err = d.Marks.Get(ctx, p); err != nil {
		return v, err
	}
	h, err := d.Hints(ctx, p, rec)
	if err != nil {
		return v, err
	}
	v.Draft, v.Generic = h.Draft, h.Generic
	return v, nil
}

// named is wake t with its text naming each sender on a machine known by id
// by this machine's name for it now. It reads the host list, so it runs only
// when a wake is about to be typed.
func (d *Deliverer) named(ctx context.Context, t core.Typing, s core.MailSummary) *core.Typing {
	shown := s.ShownBy(func(ids []string) map[string]string { return d.Machines.Names(ctx, ids) })
	t.Text = core.WakeLine(shown, d.Rules)
	return &t
}

func same(a, b *core.Typing) bool {
	return a != nil && b != nil && a.Kind == b.Kind && a.EntryID == b.EntryID
}

// Outcome is what one Advance did and what the caller should do next.
type Outcome struct {
	// Typed is the text typed, or nil.
	Typed *core.Typing
	// Acted is true when the queue or the pane changed, so the pane should be
	// decided again at once.
	Acted bool
	// Recheck is when to decide again if nothing else changes; zero means
	// nothing is pending.
	Recheck time.Time
	// Held is true when the draft guard holds queued or mailed text back. The
	// pane gives no signal when a draft goes, so the caller has to look again
	// now and then.
	Held bool
}

// Advance decides once for a pane and carries the decision out. After typing
// it blocks for the adapter's SubmitDelay, so the caller must run it per pane
// without one pane's wait delaying another.
func (d *Deliverer) Advance(ctx context.Context, p backend.PaneRef) (Outcome, error) {
	v, err := d.view(ctx, p)
	if err != nil {
		return Outcome{}, err
	}
	dec := core.Decide(v, d.Rules, d.Clock.Now())
	head, _ := core.Head(v.Queue)
	switch {
	case dec.Taken != nil:
		return d.removeTaken(ctx, p, *dec.Taken, VerdictTaken, v.Status.Effective())
	case dec.Unstall != nil:
		return d.removeTaken(ctx, p, *dec.Unstall, VerdictUnstalled, v.Status.Effective())
	case dec.Stall != nil:
		head.State = core.EntryStalled
		if err := d.Queue.Update(ctx, head); err != nil {
			return Outcome{}, err
		}
		return Outcome{Acted: true}, d.stalled(ctx, p, head, v.Status.Effective())
	case dec.Type == nil:
		pending := len(v.Queue) > 0 || len(v.Mail.Unread) > 0
		return Outcome{Recheck: dec.RecheckAt, Held: v.Draft && pending}, nil
	}

	// Decide again from a fresh read right before typing: the pane may have
	// become blocked, or the mail been read, since the first decision.
	fresh, err := d.view(ctx, p)
	if err != nil {
		return Outcome{}, err
	}
	again := core.Decide(fresh, d.Rules, d.Clock.Now())
	if !same(dec.Type, again.Type) {
		return Outcome{Recheck: again.RecheckAt, Held: fresh.Draft}, nil
	}
	// Record the typing before doing it: a watcher that dies in between then
	// finds a delivering entry (stalled on restart) and a moved notice mark,
	// and never types the same text twice.
	//
	// Both steps are compare-and-set in the store, so a second typer (another
	// watcher, a stale view) loses instead of typing the same text again.
	if again.Type.Kind == core.TypeWake {
		again.Type = d.named(ctx, *again.Type, fresh.Mail)
	}
	now := d.Clock.Now()
	typed := head.MarkTyped(now)
	kind := again.Type.Kind
	if kind == core.TypeEntry {
		if err := d.Queue.Claim(ctx, typed); err != nil {
			if errors.Is(err, store.ErrNotWaiting) {
				return Outcome{Acted: true}, nil
			}
			return Outcome{}, err
		}
	}
	var wrote core.Marks
	if err := d.Marks.Update(ctx, p, func(cur core.Marks) (core.Marks, error) {
		if kind == core.TypeWake && !sameWakeMarks(cur, fresh.Marks) {
			return cur, store.ErrConflict
		}
		wrote = cur.Typed(*again.Type, fresh.Mail, now)
		return wrote, nil
	}); err != nil {
		if kind == core.TypeEntry {
			head.State = core.EntryWaiting
			err = errors.Join(err, d.Queue.Update(ctx, head))
		}
		if errors.Is(err, store.ErrConflict) {
			return Outcome{Acted: true}, nil
		}
		return Outcome{}, err
	}
	if err := d.Backend.SendText(ctx, p, again.Type.Text); err != nil {
		// The text may or may not have reached the pane. An entry is stalled,
		// never typed again; a wake keeps LastWakeAt, so it is tried again only
		// after timing.wake_gap, and a draft guard holds it if the text is in
		// the box.
		err = errors.Join(err, d.Marks.Update(ctx, p, func(cur core.Marks) (core.Marks, error) {
			if cur.LastTypedAt.Equal(wrote.LastTypedAt) {
				cur.LastTypedAt = fresh.Marks.LastTypedAt
				if cur.NoticeMark == wrote.NoticeMark {
					cur.NoticeMark = fresh.Marks.NoticeMark
				}
			}
			return cur, nil
		}))
		if kind == core.TypeEntry {
			typed.State = core.EntryStalled
			if uerr := d.Queue.Update(ctx, typed); uerr != nil {
				err = errors.Join(err, uerr)
			} else {
				err = errors.Join(err, d.stalled(ctx, p, typed, fresh.Status.Effective()))
			}
		}
		return Outcome{}, err
	}
	submitted, err := d.submit(ctx, p, again.Type, typed, fresh.Status.Effective())
	d.Audit(context.WithoutCancel(ctx), Typed{p, again.Type.Kind, again.Type.EntryID, fresh.Status.Effective(), again.Type.Text, submitted})
	return Outcome{Typed: again.Type, Acted: true}, err
}

// removeTaken removes entry id, which the pane took, and audits verdict.
func (d *Deliverer) removeTaken(ctx context.Context, p backend.PaneRef, id, verdict string, state core.State) (Outcome, error) {
	_, _, err := d.Queue.Remove(ctx, id, store.Taken, d.Clock.Now())
	if err == nil {
		d.auditGate(ctx, p, verdict, id, state)
	}
	return Outcome{Acted: err == nil}, err
}

func (d *Deliverer) auditGate(ctx context.Context, p backend.PaneRef, verdict, id string, state core.State) {
	d.AuditGate(context.WithoutCancel(ctx), Gated{p, verdict, id, state})
}

// stalled reports an entry that has just been stored as stalled, whichever
// path stalled it: one audit line and one mail to the pane that queued it. The
// stall stands whether or not the mail goes out.
func (d *Deliverer) stalled(ctx context.Context, p backend.PaneRef, e core.Entry, state core.State) error {
	send, err := d.reportStall(ctx, p, e, state)
	if send != nil {
		send(ctx)
	}
	return err
}

// reportStall writes the stalled audit line and mails a queuer on this
// machine. A queuer on another machine is mailed by the send it returns, so the
// caller chooses when the Peer call runs and the context that can end it.
func (d *Deliverer) reportStall(ctx context.Context, p backend.PaneRef, e core.Entry, state core.State) (send func(context.Context), err error) {
	d.auditGate(ctx, p, VerdictStalled, e.ID, state)
	to, host, err := d.byTarget(ctx, e)
	if err != nil {
		d.Logf("stall mail for %s to %s: %v", e.ID, e.By, err)
		d.auditGate(ctx, p, VerdictMailFailed, e.ID, state)
		return nil, nil
	}
	if to.Host == "" {
		return nil, d.mailStall(ctx, p, e)
	}
	if to.Query == "" {
		d.auditGate(ctx, p, VerdictMailSkipped, e.ID, state)
		return nil, nil
	}
	return d.remoteStallMail(ctx, p, e, host, to, state), nil
}

// byTarget is where a stalled entry's By points, and the machine it names
// when that is another: by its host id when it was queued with one, else by
// name.
func (d *Deliverer) byTarget(ctx context.Context, e core.Entry) (core.Target, remote.Dest, error) {
	if e.ByHostID != "" {
		return d.byMachine(ctx, e)
	}
	return d.byName(ctx, e.By)
}

// byMachine is where e's By points on the machine with e's ByHostID: a pane
// here when that is this machine. One that no longer names a machine is an
// error, as for a name.
func (d *Deliverer) byMachine(ctx context.Context, e core.Entry) (core.Target, remote.Dest, error) {
	pane, _, _ := core.SplitHost(e.By)
	w, err := d.Machines.Whereabouts(ctx, e.ByHostID)
	switch {
	case err != nil:
		return core.Target{Query: e.By}, remote.Dest{}, err
	case w.Place == remote.Shared:
		return core.Target{Query: e.By}, remote.Dest{}, &remote.SharedIDError{ID: e.ByHostID}
	case w.Place != remote.Found:
		return core.Target{Query: e.By}, remote.Dest{}, fmt.Errorf("no listed machine has the host id %s", e.ByHostID)
	case w.Machine.Self:
		return core.Target{Query: pane}, remote.Dest{}, nil
	}
	h, err := w.Machine.Dest()
	if err != nil {
		return core.Target{Query: e.By}, remote.Dest{}, err
	}
	return core.Target{Host: h.Name, Query: pane}, h, nil
}

// byName is where a stalled entry's By points, and the machine it names
// when that is another, by name.
func (d *Deliverer) byName(ctx context.Context, by string) (core.Target, remote.Dest, error) {
	return d.Machines.QueuedBy(ctx, by)
}

// remoteStallMail is the one mail to a queuer on host, another machine, sent
// through the outbox, which holds it while that machine cannot be reached. A
// refusal is audited; no pane sent the mail, so nobody is told.
func (d *Deliverer) remoteStallMail(ctx context.Context, p backend.PaneRef, e core.Entry, host remote.Dest, to core.Target, state core.State) func(context.Context) {
	panes, err := d.Backend.ListPanes(ctx)
	label, found := backend.LabelOf(panes, p)
	if err != nil && !found {
		d.Logf("stall mail for %s: label of %s: %v", e.ID, p.Pane, err)
	}
	self := d.selfRef(ctx, e)
	here := shellQuote(label + "@" + self)
	subject, body := stallText(e.ID, label+"@"+cmp.Or(d.Self, self),
		"rex-agents capture-pane -w "+here, "rex-agents queue ls --host "+self,
		"rex-agents queue rm "+e.ID+" --host "+self)
	m := store.HeldMail{
		ID: rand.Text(), Target: to.Query, From: remote.Origin{Host: d.Self, Pane: p.Pane, Label: label},
		Subject: subject, Body: body, Stall: true,
	}
	return func(ctx context.Context) {
		out, err := d.Outbox.Send(ctx, host, m)
		if err == nil && out.Err != nil {
			err = out.Err
		}
		if err == nil && !out.Held && out.Reply.Exit != 0 {
			err = fmt.Errorf("exit %d: %s", out.Reply.Exit, strings.TrimSpace(out.Reply.Stderr))
		}
		if err != nil {
			d.Logf("stall mail for %s to %s@%s: %v", e.ID, to.Query, to.Host, err)
			d.auditGate(ctx, p, VerdictMailFailed, e.ID, state)
		}
	}
}

// selfRef is how the commands in a stall mail name this machine to the
// machine e was queued from: by its host id when that machine gave its own,
// or when this machine has no host.name, so they work whatever label this
// machine has there, else by host.name, which an older rex-agents there
// still reads.
func (d *Deliverer) selfRef(ctx context.Context, e core.Entry) string {
	if e.ByHostID == "" && d.Self != "" {
		return d.Self
	}
	if id, err := d.Machines.OwnID(ctx); err == nil && id != "" {
		return id
	}
	return d.Self
}

// stallText is the stall mail's subject and body. name is the stalled pane as
// the reader addresses it; capture, list and remove are the commands to run.
func stallText(id, name, capture, list, remove string) (subject, body string) {
	return "queue " + id + " stalled",
		"Pane " + name + " did not take queue entry " + id + "; its text may still sit in the input box. " +
			"Check with `" + capture + "` and `" + list + "` before acting. " +
			"Pressing Enter there submits it; `" + remove + "` drops it and releases the queue."
}

// mailStall tells the pane that queued a stalled entry, best effort: an entry
// with no By, or a By that names no pane or several on the stalled pane's
// host, mails no one.
func (d *Deliverer) mailStall(ctx context.Context, p backend.PaneRef, e core.Entry) error {
	if e.By == "" {
		return nil
	}
	panes, err := d.Backend.ListPanes(ctx)
	if err != nil {
		return err
	}
	var to []backend.PaneRef
	for _, info := range panes {
		if info.Ref.Host == p.Host && (info.Label == e.By || backend.ShortID(info.Ref.Pane) == e.By) {
			to = append(to, info.Ref)
		}
	}
	if len(to) != 1 {
		return nil
	}
	label, _ := backend.LabelOf(panes, p)
	quoted := shellQuote(label)
	subject, body := stallText(e.ID, label,
		"rex-agents capture-pane -w "+quoted, "rex-agents queue ls -w "+quoted, "rex-agents queue rm "+e.ID)
	_, err = d.Mail.Send(ctx, to[0], store.Message{
		From: store.Sender{Pane: p, Label: label}, Subject: subject, Body: body, SentAt: d.Clock.Now(),
	})
	if errors.Is(err, store.ErrUndeliverable) {
		return nil
	}
	return err
}

// shellQuote is s as one shell word: bare when it has only safe characters,
// else single-quoted.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, shellSafe) == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const shellSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-"

// submit waits the adapter's delay, re-reads the pane, and presses Enter only
// if it can still be typed into. Anything else leaves the text unsent: Claude's
// trust dialog defaults to "No, exit", so Enter on a blocked pane is never
// safe. An entry that was not submitted is stalled, so it is never typed again.
func (d *Deliverer) submit(ctx context.Context, p backend.PaneRef, t *core.Typing, entry core.Entry, state core.State) (bool, error) {
	hold := func(cause error) (bool, error) {
		if t.Kind != core.TypeEntry {
			return false, cause
		}
		entry.State = core.EntryStalled
		// The caller's context may be the reason we are here: the stall is
		// still stored and reported, but a mail to another machine ends with it.
		keep := context.WithoutCancel(ctx)
		if err := d.Queue.Update(keep, entry); err != nil {
			return false, errors.Join(cause, err)
		}
		send, err := d.reportStall(keep, p, entry, state)
		if send != nil {
			send(ctx)
		}
		return false, errors.Join(cause, err)
	}
	delay, err := d.Submit.Delay(ctx, p)
	if err != nil {
		return hold(err)
	}
	if err := clock.Sleep(ctx, d.Clock, delay); err != nil {
		return hold(err)
	}
	snap, err := d.snapshot(ctx, p)
	if err != nil {
		return hold(err)
	}
	state = snap.Effective()
	blocked, err := d.Submit.ScreenBlocked(ctx, p)
	if err != nil {
		return hold(err)
	}
	if blocked || !d.Rules.Typable(snap.Effective()) {
		return hold(nil)
	}
	if err := d.Backend.SendKey(ctx, p, backend.KeyEnter); err != nil {
		return hold(err)
	}
	return true, nil
}

// RemoveEntry is `queue rm`. Removing a stalled entry releases the queue.
func (d *Deliverer) RemoveEntry(ctx context.Context, id string) error {
	pane, e, err := d.Queue.Remove(ctx, id, store.Removed, d.Clock.Now())
	if err != nil || e.State != core.EntryStalled {
		return err
	}
	return d.Marks.Update(ctx, pane, func(m core.Marks) (core.Marks, error) { return m.Released(d.Clock.Now()), nil })
}

// sameWakeMarks reports whether the marks a wake was decided from are still
// the stored ones: another typer, or a hook, has not moved them since.
func sameWakeMarks(cur, was core.Marks) bool {
	return cur.NoticeMark == was.NoticeMark && cur.LastWakeAt.Equal(was.LastWakeAt) && cur.LastTypedAt.Equal(was.LastTypedAt) &&
		cur.TurnStartedAt.Equal(was.TurnStartedAt)
}

// PaneClosed drops everything kept for a pane that no longer exists.
func (d *Deliverer) PaneClosed(ctx context.Context, p backend.PaneRef) error {
	d.mu.Lock()
	delete(d.seen, p.Key())
	d.mu.Unlock()
	if err := d.Queue.Drop(ctx, p); err != nil {
		return err
	}
	if err := d.Marks.Drop(ctx, p); err != nil {
		return err
	}
	return d.Mail.Close(ctx, p, d.Clock.Now())
}

// Recover runs when the watcher starts: an entry found mid-delivery may or
// may not have been typed, so it becomes stalled and is never typed again. The
// queuer is told as for any stall, best effort: the backend may not be
// connected yet, and a failed mail must not stop the watcher from starting.
func (d *Deliverer) Recover(ctx context.Context) error {
	// Mails to other machines go at once, so a machine that is down delays
	// the start by one remote timeout, not one per entry.
	var sends sync.WaitGroup
	defer sends.Wait()
	all, err := d.Queue.ListAll(ctx)
	switch {
	case errors.Is(err, store.ErrUnreadablePane):
		d.Logf("recover: %v", err)
	case err != nil:
		return err
	}
	for _, pe := range all {
		e := core.RecoverDelivering(pe.Entry)
		if e.State == pe.Entry.State {
			continue
		}
		if err := d.Queue.Update(ctx, e); err != nil {
			return err
		}
		state := core.Unknown
		if snap, err := d.snapshot(ctx, pe.Pane); err == nil {
			state = snap.Effective()
		}
		send, err := d.reportStall(ctx, pe.Pane, e, state)
		if err != nil {
			d.Logf("recover: stall of %s not reported: %v", e.ID, err)
		}
		if send != nil {
			sends.Add(1)
			go func() {
				defer sends.Done()
				send(ctx)
			}()
		}
	}
	return nil
}

// TypingAction is the audit action for a kind of typing.
func TypingAction(k core.TypingKind) string {
	if k == core.TypeWake {
		return "wake"
	}
	return "type"
}

// Verdict is the audit verdict: whether Enter was pressed.
func (t Typed) Verdict() string {
	if t.Submitted {
		return "submitted"
	}
	return "held"
}
