package remote

import "github.com/lapierrejl/rex-agents/internal/config"

// Dest is where one call goes: a machine as this one worked it out for the
// call, and the server the attempt uses.
type Dest struct {
	// Name is the name the machine was asked for by, else the one it is
	// shown by: what the person is told, and what is read again.
	Name    string
	Server  string
	Program []string
	// ID is the machine's host id, which Server must answer with when Check
	// is CheckID.
	ID    string
	Check Check
	// Routes are the servers Server may be replaced by, in the order to try
	// them, when Check is CheckID.
	Routes []string
	Asked  Asked
}

// Check is what a call checks that its server is.
type Check int

const (
	// CheckNone: nothing; the machine gives no host id.
	CheckNone Check = iota
	// CheckID: that the server answers with the host id ID.
	CheckID
)

// Asked is how a call's machine was asked for, which decides what reading it
// again may find.
type Asked int

const (
	// AskedByID: an id, which names one machine only.
	AskedByID Asked = iota
	// AskedByName: a name, which may follow the machine to another id.
	AskedByName
)

// DestNamed is the machine the entry h names, as it is: no id is checked.
func DestNamed(h config.Host) Dest {
	return Dest{Name: h.Name, Server: h.Server, Program: h.Program, Check: CheckNone, Asked: AskedByName}
}
