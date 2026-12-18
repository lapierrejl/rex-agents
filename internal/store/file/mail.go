//go:build unix

package file

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

type senderJSON struct {
	paneJSON
	Label   string `json:"label"`
	HostID  string `json:"host_id,omitempty"`
	Claimed string `json:"claimed,omitempty"`
}

type messageJSON struct {
	ID       uint64     `json:"id"`
	From     senderJSON `json:"from"`
	Subject  string     `json:"subject"`
	Body     string     `json:"body"`
	SentAt   time.Time  `json:"sent_at"`
	ReadAt   time.Time  `json:"read_at,omitzero"`
	OriginID string     `json:"origin_id,omitempty"`
}

type mailDoc struct {
	Version  int           `json:"version"`
	NextID   uint64        `json:"next_id"`
	Closed   bool          `json:"closed,omitempty"`
	ClosedAt time.Time     `json:"closed_at,omitzero"`
	Messages []messageJSON `json:"messages"`
}

func (m messageJSON) message() store.Message {
	return store.Message{
		ID:      m.ID,
		From:    store.Sender{Pane: m.From.ref(), Label: m.From.Label, HostID: m.From.HostID, Claimed: m.From.Claimed},
		Subject: m.Subject, Body: m.Body, SentAt: m.SentAt, ReadAt: m.ReadAt, OriginID: m.OriginID,
	}
}

type Mail struct{ s *Store }

func (s *Store) Mail() *Mail { return &Mail{s} }

func (m *Mail) read(p backend.PaneRef) (mailDoc, error) {
	dir, err := m.s.paneDir(p)
	if err != nil {
		return mailDoc{}, err
	}
	var d mailDoc
	_, err = load(filepath.Join(dir, mailFile), &d)
	return d, err
}

// update runs fn on the pane's mailbox under its lock and saves it if fn
// succeeds.
func (m *Mail) update(ctx context.Context, p backend.PaneRef, fn func(*mailDoc) error) error {
	return m.s.withPane(ctx, p, func(dir string) error {
		path := filepath.Join(dir, mailFile)
		var d mailDoc
		if _, err := load(path, &d); err != nil {
			return err
		}
		if err := fn(&d); err != nil {
			return err
		}
		d.Version = Version
		return save(path, d)
	})
}

func (m *Mail) Send(ctx context.Context, to backend.PaneRef, msg store.Message) (id uint64, err error) {
	err = m.update(ctx, to, func(d *mailDoc) error {
		for _, old := range d.Messages {
			if msg.Duplicate(old.message()) {
				id = old.ID
				return nil
			}
		}
		if d.Closed {
			return store.ErrUndeliverable
		}
		d.NextID++
		id = d.NextID
		d.Messages = append(d.Messages, messageJSON{
			ID: id, From: senderJSON{toJSON(msg.From.Pane), msg.From.Label, msg.From.HostID, msg.From.Claimed},
			Subject: msg.Subject, Body: msg.Body, SentAt: msg.SentAt, OriginID: msg.OriginID,
		})
		return nil
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (m *Mail) Unread(_ context.Context, p backend.PaneRef) ([]store.Message, error) {
	d, err := m.read(p)
	if err != nil {
		return nil, err
	}
	var out []store.Message
	for _, msg := range d.Messages {
		if msg.ReadAt.IsZero() {
			out = append(out, msg.message())
		}
	}
	return out, nil
}

func (m *Mail) MarkRead(ctx context.Context, p backend.PaneRef, ids []uint64, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	// Do not create the pane's directory just to say there is nothing to mark.
	if d, err := m.read(p); err != nil {
		return err
	} else if len(d.Messages) == 0 {
		return fmt.Errorf("no message %d", ids[0])
	}
	return m.update(ctx, p, func(d *mailDoc) error {
		byID := map[uint64]*messageJSON{}
		for i := range d.Messages {
			byID[d.Messages[i].ID] = &d.Messages[i]
		}
		for _, id := range ids {
			if byID[id] == nil {
				return fmt.Errorf("no message %d", id)
			}
		}
		for _, id := range ids {
			byID[id].ReadAt = at
		}
		return nil
	})
}

// Close is a no-op on a mailbox that is already closed: no write, so the pane's
// last-touched time (which Prune counts from) does not move.
func (m *Mail) Close(ctx context.Context, p backend.PaneRef, at time.Time) error {
	if d, err := m.read(p); err != nil {
		return err
	} else if d.Closed {
		return nil
	}
	return m.update(ctx, p, func(d *mailDoc) error {
		if !d.Closed {
			d.Closed, d.ClosedAt = true, at
		}
		return nil
	})
}

func (m *Mail) Summary(ctx context.Context, p backend.PaneRef) (core.MailSummary, error) {
	d, err := m.read(p)
	if err != nil {
		return core.MailSummary{}, err
	}
	if d.Closed {
		return core.MailSummary{Closed: true}, nil
	}
	unread, err := m.Unread(ctx, p)
	var s core.MailSummary
	for _, msg := range unread {
		s.Unread = append(s.Unread, core.MailItem{ID: msg.ID, Sender: msg.From.Label, Host: msg.From.Host(), HostID: msg.From.HostID, SentAt: msg.SentAt})
	}
	return s, err
}

var _ store.MailStore = (*Mail)(nil)
