//go:build unix

package file

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

const (
	outboxDir = "outbox"
	byIDDir   = "by-id"
)

// outboxDoc is one file of held mail. A named file holds mail under the name
// it was addressed by, Host; a by-id file, under outbox/by-id, holds mail
// for the machine with HostID, each message with the name it was addressed
// by, and Host is the first one's.
type outboxDoc struct {
	Version  int        `json:"version"`
	Host     string     `json:"host"`
	HostID   string     `json:"host_id,omitempty"`
	Messages []heldJSON `json:"messages"`
}

type originJSON struct {
	Host  string `json:"host"`
	Pane  string `json:"pane,omitempty"`
	Label string `json:"label,omitempty"`
}

type heldJSON struct {
	ID        string     `json:"id"`
	Host      string     `json:"host,omitempty"`
	Target    string     `json:"target"`
	From      originJSON `json:"from"`
	Subject   string     `json:"subject"`
	Body      string     `json:"body"`
	HeldAt    time.Time  `json:"held_at"`
	LastTry   time.Time  `json:"last_try,omitzero"`
	Attempts  int        `json:"attempts"`
	Unknown   bool       `json:"unknown,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	Stall     bool       `json:"stall,omitempty"`
	GaveUp    string     `json:"gave_up,omitempty"`
}

// heldToJSON is m as its file keeps it: a named file has its name once, in
// the document, and a by-id file has it on each message.
func heldToJSON(m store.HeldMail) heldJSON {
	j := heldJSON{
		ID: m.ID, Target: m.Target, From: originJSON{m.From.Host, m.From.Pane, m.From.Label},
		Subject: m.Subject, Body: m.Body, HeldAt: m.HeldAt, LastTry: m.LastTry,
		Attempts: m.Attempts, Unknown: m.Unknown, LastError: m.LastError, Stall: m.Stall, GaveUp: m.GaveUp,
	}
	if _, ok := m.For.ID(); ok {
		j.Host = m.Host
	}
	return j
}

func (j heldJSON) held(f store.HeldFor, docHost string) store.HeldMail {
	return store.HeldMail{
		ID: j.ID, For: f, Host: cmp.Or(j.Host, docHost), Target: j.Target,
		From:    remote.Origin{Host: j.From.Host, Pane: j.From.Pane, Label: j.From.Label},
		Subject: j.Subject, Body: j.Body, HeldAt: j.HeldAt, LastTry: j.LastTry,
		Attempts: j.Attempts, Unknown: j.Unknown, LastError: j.LastError, Stall: j.Stall, GaveUp: j.GaveUp,
	}
}

// Outbox is outbox/<host>.json under the state dir for mail held by name,
// and outbox/by-id/<host_id>.json for mail held by host id. Writes take the
// state dir's lock, since the limit spans every file.
type Outbox struct{ s *Store }

func (s *Store) Outbox() *Outbox { return &Outbox{s} }

var _ store.Outbox = (*Outbox)(nil)

func (o *Outbox) root() string { return filepath.Join(o.s.o.Dir, outboxDir) }

func (o *Outbox) byIDRoot() string { return filepath.Join(o.root(), byIDDir) }

func (o *Outbox) path(f store.HeldFor) (string, error) {
	dir, key := o.root(), ""
	if name, ok := f.Name(); ok {
		key = name
	}
	if id, ok := f.ID(); ok {
		dir, key = o.byIDRoot(), id
	}
	n, err := encodeName(key)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, n+".json"), nil
}

func (o *Outbox) Hold(ctx context.Context, m store.HeldMail) error {
	path, err := o.path(m.For)
	if err != nil {
		return err
	}
	return o.s.rootLocked(ctx, func() error {
		all, err := o.Held(ctx)
		if err != nil {
			return err
		}
		n := 0
		for _, ms := range all {
			n += len(ms)
		}
		if limit := o.s.o.Rules.OutboxMessages; n >= limit {
			return fmt.Errorf("%w: %d messages are held (limits.outbox_messages)", store.ErrOutboxFull, n)
		}
		if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
			return err
		}
		doc := newDoc(m, all[m.For])
		for _, h := range all[m.For] {
			doc.Messages = append(doc.Messages, heldToJSON(h))
		}
		doc.Messages = append(doc.Messages, heldToJSON(m))
		return save(path, doc)
	})
}

// newDoc is the document for m's file, whose messages are before.
func newDoc(m store.HeldMail, before []store.HeldMail) outboxDoc {
	doc := outboxDoc{Version: Version, Host: m.Host}
	if len(before) > 0 {
		doc.Host = before[0].Host
	}
	if id, ok := m.For.ID(); ok {
		doc.HostID = id
	}
	return doc
}

func (o *Outbox) Held(context.Context) (map[store.HeldFor][]store.HeldMail, error) {
	out := map[store.HeldFor][]store.HeldMail{}
	if err := o.readDir(o.root(), byName, out); err != nil {
		return nil, err
	}
	if err := o.readDir(o.byIDRoot(), byHostID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// byName and byHostID are the file a document in outbox and in outbox/by-id
// holds mail for.
func byName(d outboxDoc) store.HeldFor { return store.ForName(d.Host) }

func byHostID(d outboxDoc) store.HeldFor { return store.ForID(d.HostID) }

// readDir adds the held mail in the files of dir to out, under the file
// heldFor says each document holds mail for.
func (o *Outbox) readDir(dir string, heldFor func(outboxDoc) store.HeldFor, out map[store.HeldFor][]store.HeldMail) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var doc outboxDoc
		ok, err := loadOutbox(filepath.Join(dir, e.Name()), &doc)
		if err != nil {
			return err
		}
		if !ok || len(doc.Messages) == 0 {
			continue
		}
		f := heldFor(doc)
		for _, j := range doc.Messages {
			out[f] = append(out[f], j.held(f, doc.Host))
		}
	}
	return nil
}

func (o *Outbox) Update(ctx context.Context, m store.HeldMail) error {
	return o.edit(ctx, m.For, m.ID, func(ms []heldJSON, i int) []heldJSON {
		ms[i] = heldToJSON(m)
		return ms
	})
}

func (o *Outbox) Remove(ctx context.Context, f store.HeldFor, id string) error {
	return o.edit(ctx, f, id, func(ms []heldJSON, i int) []heldJSON {
		return append(ms[:i], ms[i+1:]...)
	})
}

// edit changes the held message id in f's file under the lock; a file left
// with no messages is removed.
func (o *Outbox) edit(ctx context.Context, f store.HeldFor, id string, fn func([]heldJSON, int) []heldJSON) error {
	path, err := o.path(f)
	if err != nil {
		return err
	}
	return o.s.rootLocked(ctx, func() error {
		var doc outboxDoc
		if _, err := loadOutbox(path, &doc); err != nil {
			return err
		}
		for i, j := range doc.Messages {
			if j.ID != id {
				continue
			}
			doc.Messages = fn(doc.Messages, i)
			if len(doc.Messages) == 0 {
				return os.Remove(path)
			}
			doc.Version = Version
			return save(path, doc)
		}
		return fmt.Errorf("%w: %s for %s", store.ErrNotHeld, id, f)
	})
}

// loadOutbox is load for one host's file. Every send and retry reads all of
// them, so one that cannot be read stops mail to every other machine until it
// is moved aside.
func loadOutbox(path string, doc *outboxDoc) (bool, error) {
	ok, err := load(path, doc)
	if err != nil {
		return false, fmt.Errorf("%w: move it aside to send mail to other machines again; the mail held in it is not sent", err)
	}
	return ok, nil
}
