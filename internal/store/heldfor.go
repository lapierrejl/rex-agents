package store

// HeldFor is which file held mail is kept in: under the name it was
// addressed by, for a machine whose host id was not known, or under its
// machine's host id. It is comparable, so a map key.
type HeldFor struct {
	kind heldKind
	key  string
}

type heldKind int

const (
	heldByName heldKind = iota + 1
	heldByID
)

// ForName is the file of mail held under the name it was addressed by.
func ForName(name string) HeldFor { return HeldFor{heldByName, name} }

// ForID is the file of mail held for the machine with host id id.
func ForID(id string) HeldFor { return HeldFor{heldByID, id} }

// Name is the name f holds mail under, when it is a named file.
func (f HeldFor) Name() (string, bool) { return f.keyIf(heldByName) }

// ID is the host id f holds mail for, when it is a by-id file.
func (f HeldFor) ID() (string, bool) { return f.keyIf(heldByID) }

func (f HeldFor) keyIf(k heldKind) (string, bool) {
	if f.kind != k {
		return "", false
	}
	return f.key, true
}

// String is f for logs: the name, or "id " and the host id.
func (f HeldFor) String() string {
	if f.kind == heldByID {
		return "id " + f.key
	}
	return f.key
}
