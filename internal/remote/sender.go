package remote

import (
	"context"
	"errors"
	"strings"
)

// Claim is who a sender says it is: the name it goes by and the host id it
// gave, "" from a sender that gives none.
type Claim struct{ Name, ID string }

var (
	// ErrSenderHere is a sender whose name reaches this very server.
	ErrSenderHere = errors.New("the sender's name reaches this machine")
	// ErrIDOurs is why a sender is known only by its name: its host id is
	// this machine's own.
	ErrIDOurs = errors.New("its host id is this machine's own")
	// ErrIDShared is why a sender is known only by its name: two machines
	// here answer with its host id.
	ErrIDShared = errors.New("its host id is shared with another machine here")
	// ErrIDUnread is why a sender is known only by its name: no listed
	// machine has answered here with its host id.
	ErrIDUnread = errors.New("no listed machine has answered here with its host id")
)

// OtherSenderError is a sender whose name is listed here for a machine with
// another host id.
type OtherSenderError struct{ Name string }

func (e *OtherSenderError) Error() string { return e.Name + " is another machine here" }

// idAnswer is what this machine found for the host id a sender gave.
type idAnswer int

const (
	idNotGiven idAnswer = iota
	idOfListed          // one listed machine has it, read from a route still listed
	idOurs              // it is this machine's own
	idShared            // two listed machines answer with it
	idUnheard           // none answered with it, and some listed machine gave no answer
	idAbsent            // every listed machine is known to have another id
)

// nameAnswer is what this machine found for the name a sender gave.
type nameAnswer int

const (
	nameNotListed nameAnswer = iota
	nameOwn                  // this machine's host.name
	nameHere                 // listed, and reaches this very server
	nameListed               // listed; its id was not asked, or gave nothing usable
	nameOtherID              // listed, with a host id other than the one claimed
)

// verdict is how an admitted sender is known.
type verdict int

const (
	byID verdict = iota + 1
	byName
)

// admit is who is let in, the table of DESIGN-remote.md section 7, for the
// sender c and what was found for its id and its name. A sender let in by
// name is stored without an id.
func admit(c Claim, id idAnswer, name nameAnswer) (verdict, error) {
	switch {
	case id == idOfListed:
		return byID, nil
	case name == nameOwn:
		return 0, ErrOwnHost
	case name == nameNotListed:
		return 0, unlisted(id)
	case name == nameHere:
		return 0, ErrSenderHere
	case name == nameOtherID && (id == idUnheard || id == idAbsent):
		return 0, &OtherSenderError{Name: c.Name}
	}
	return byName, nil
}

// unlisted is the refusal of a name that is not listed, with why its id did
// not stand in for it. An unheard id is a refusal to try again later.
func unlisted(id idAnswer) error {
	switch id {
	case idOurs:
		return errors.Join(ErrUnknownHost, ErrIDOurs)
	case idShared:
		return errors.Join(ErrUnknownHost, ErrIDShared)
	case idUnheard:
		return errors.Join(ErrUnknownHost, ErrIDUnread)
	}
	return ErrUnknownHost
}

// Sender is the machine a command came from, when this machine runs commands
// for it: by its id when that names one listed machine, else by the name it
// claimed, with no ID. It fails with ErrOwnHost, ErrUnknownHost (joined with
// ErrIDOurs, ErrIDShared or ErrIDUnread when an id was given), ErrSenderHere, an
// *OtherSenderError, or the host list's error for a name not in [hosts].
func (d Directory) Sender(ctx context.Context, c Claim) (Machine, error) {
	entries, listErr := d.Entries(ctx)
	id, m := d.senderID(ctx, entries, listErr, c.ID)
	listed := ListedAs(entries)
	if listErr != nil {
		listed = ListUnknown()
	}
	name := nameListed
	if id != idOfListed {
		name = d.senderName(ctx, entries, listed, c, id)
	}
	if name == nameNotListed && listErr != nil {
		return Machine{}, listErr
	}
	v, err := admit(c, id, name)
	switch {
	case err != nil:
		return Machine{}, err
	case v == byID:
		return m, nil
	}
	return Machine{Name: c.Name}, nil
}

// senderID is what id names among entries, and the machine when it is one
// listed machine. While the host list cannot be read the id is unheard.
func (d Directory) senderID(ctx context.Context, entries []Entry, listErr error, id string) (idAnswer, Machine) {
	if id == "" {
		return idNotGiven, Machine{}
	}
	if self, err := d.OwnID(ctx); err == nil && self == id {
		return idOurs, Machine{}
	}
	if listErr != nil {
		return idUnheard, Machine{}
	}
	w := d.whereabouts(ctx, d.cached(ctx), entries, id)
	return idOf(w, id), w.Machine
}

// idOf is what w, where the id a sender gave is, says of that id.
func idOf(w Whereabouts, id string) idAnswer {
	switch {
	case w.Place == Found && w.Machine.Self:
		return idOurs
	case w.Place == Found && w.Machine.ID == id:
		return idOfListed
	case w.Place == Shared:
		return idShared
	case w.Place == Unheard:
		return idUnheard
	}
	return idAbsent
}

// senderName is what c's name is among entries, which listed says are every
// entry or not. Its id is read only when the sender gave one, so a sender
// that gives none costs no more than a lookup.
func (d Directory) senderName(ctx context.Context, entries []Entry, listed Listed, c Claim, id idAnswer) nameAnswer {
	if d.isSelfName(c.Name) {
		return nameOwn
	}
	e, ok := find(entries, c.Name)
	switch {
	case !ok:
		return nameNotListed
	case id == idNotGiven:
		return nameListed
	}
	m := d.known(ctx, e, c.Name, listed)
	switch {
	case m.Self:
		return nameHere
	case m.ID != "" && m.ID != c.ID:
		return nameOtherID
	}
	return nameListed
}

// SentBy is a message's sending machine as stored: this machine's name for
// it, the name it gave for itself ("" when that was not kept) and its host id
// ("" when it was known by name alone).
type SentBy struct{ Host, Claimed, ID string }

// SameSender reports whether two messages came from one machine: by host id
// when both have one, else when a name one is known by, here or by its own
// claim, is a name the other is known by.
func SameSender(a, b SentBy) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	for _, n := range []string{a.Host, a.Claimed} {
		if n != "" && (strings.EqualFold(n, b.Host) || strings.EqualFold(n, b.Claimed)) {
			return true
		}
	}
	return false
}
