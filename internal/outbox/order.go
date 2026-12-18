package outbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// heldFor is the file mail for to is held in: under its host id when the
// call checks one, else under its name.
func heldFor(to remote.Dest) store.HeldFor {
	if to.Check == remote.CheckID {
		return store.ForID(to.ID)
	}
	return store.ForName(to.Name)
}

// holdIn is the file new mail for to goes in: heldFor(to), except that mail
// for a name with no id goes behind mail addressed by that name and held by
// id, in the file whose message by that name was held last.
func holdIn(to remote.Dest, held map[store.HeldFor][]store.HeldMail) store.HeldFor {
	f := heldFor(to)
	if _, named := f.Name(); !named {
		return f
	}
	var last time.Time
	for g, ms := range held {
		if _, byID := g.ID(); !byID {
			continue
		}
		for _, m := range ms {
			if m.Host == to.Name && m.HeldAt.After(last) {
				f, last = g, m.HeldAt
			}
		}
	}
	return f
}

// behind is why new mail for f is held without a call, when it is: earlier
// mail held in f, or, for mail held by id, mail held under a name that means
// that machine now.
func (o *Outbox) behind(ctx context.Context, f store.HeldFor, held map[store.HeldFor][]store.HeldMail) (string, bool) {
	if n := len(held[f]); n > 0 {
		return fmt.Sprintf("%d earlier message(s) are held for it", n), true
	}
	if o.waitsForNamed(ctx, f, held) {
		return "earlier mail for it is held under its name", true
	}
	return "", false
}

// waitsForNamed reports whether mail held by id in f waits behind mail held
// under a name. A name that cannot be looked up now may mean that machine,
// so the mail waits.
func (o *Outbox) waitsForNamed(ctx context.Context, f store.HeldFor, held map[store.HeldFor][]store.HeldMail) bool {
	id, ok := f.ID()
	if !ok {
		return false
	}
	means, err := o.namedNow(ctx, held)
	return err != nil || mustWait(id, held, means)
}

// nameLost reports whether err says a name, an id typed as one, no longer
// names one machine: two machines share the id, or what was kept for it is
// another machine now. No later try will find it.
func nameLost(err error) bool {
	var shared *remote.SharedIDError
	var changed *remote.ChangedError
	return errors.As(err, &shared) || errors.As(err, &changed)
}

// namedNow is the host id that each name with mail held under it means now,
// for the names that mean a machine with one. A name that names no machine
// now means none.
func (o *Outbox) namedNow(ctx context.Context, held map[store.HeldFor][]store.HeldMail) (map[string]string, error) {
	out := map[string]string{}
	for f, ms := range held {
		name, ok := f.Name()
		if !ok || len(ms) == 0 {
			continue
		}
		to, found, err := o.Machines.HostNamed(ctx, name)
		switch {
		case errors.Is(err, remote.ErrThisMachine), nameLost(err):
		case err != nil:
			return nil, err
		case found && to.Check == remote.CheckID:
			out[name] = to.ID
		}
	}
	return out, nil
}

// mustWait reports whether mail for the machine with host id id waits
// behind a named file: one holds mail, and its name means that machine now,
// as means gives each name's host id.
func mustWait(id string, held map[store.HeldFor][]store.HeldMail, means map[string]string) bool {
	for f, ms := range held {
		if name, ok := f.Name(); ok && len(ms) > 0 && means[name] == id {
			return true
		}
	}
	return false
}

// decision is what a round does with the mail held in one file.
type decision struct {
	action action
	// to is the machine to call, for sendTo.
	to remote.Dest
	// why is the reason a giveUp gives in its notice.
	why string
}

type action int

const (
	// sendTo: call the machine with the file's host id.
	sendTo action = iota + 1
	// sendByName: call the machine by the name each message was addressed
	// by: a named file, or an id two machines share.
	sendByName
	// keep: call nothing this round; the machine may be asleep.
	keep
	// giveUp: give every message up with why; no machine here has the id.
	giveUp
)

// decide is what a round does with the mail held in f: for a by-id file,
// as where its machine is now says.
func (o *Outbox) decide(ctx context.Context, f store.HeldFor) decision {
	id, ok := f.ID()
	if !ok {
		return decision{action: sendByName}
	}
	w, err := o.Machines.Whereabouts(ctx, id)
	if err != nil {
		return decision{action: keep}
	}
	switch w.Place {
	case remote.Found:
		to, err := w.Machine.Dest()
		if err != nil {
			return decision{action: giveUp, why: fmt.Sprintf("host id %s: %v", id, err)}
		}
		return decision{action: sendTo, to: to}
	case remote.Shared:
		return decision{action: sendByName}
	case remote.Absent:
		return decision{action: giveUp, why: fmt.Sprintf("no listed machine has the host id %s any more", id)}
	}
	return decision{action: keep}
}
