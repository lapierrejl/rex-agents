package core

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// MailItem is one unread message as the wake rules see it: never its subject
// or body.
type MailItem struct {
	ID     uint64
	Sender string
	// Host is the sender's machine, "" for this one. HostID is its host id,
	// "" when it is known by name alone.
	Host, HostID string
	SentAt       time.Time
}

// MailSummary is what the rules see of a mailbox. A closed mailbox (its pane is
// gone) has no unread items here, whatever it still holds.
type MailSummary struct {
	Unread []MailItem
	Closed bool
}

// Marks is the watcher's per-pane bookkeeping.
type Marks struct {
	LastTypedAt, LastWakeAt time.Time
	// ReleasedAt is when a stalled entry was removed from the queue.
	ReleasedAt time.Time
	// NoticeMark is the newest message id already announced, by hook or wake.
	NoticeMark uint64
	// StartedAt is when start-agent started the pane; only such panes are
	// answered for dialogs. TrustTried is the id of the trust dialog whose keys
	// were last sent, so the same dialog is never keyed twice.
	StartedAt  time.Time
	TrustTried string
	// TurnEndedAt and TurnStartedAt come from the harness's turn hooks. The
	// turn has ended while TurnEndedAt is later than TurnStartedAt.
	TurnEndedAt, TurnStartedAt time.Time
}

var ErrBodyTooLarge = errors.New("mail body is too large")

func ValidateBody(body string, r Rules) error {
	if len(body) > r.MailBodyBytes {
		return fmt.Errorf("%w: %d bytes, limit %d", ErrBodyTooLarge, len(body), r.MailBodyBytes)
	}
	return nil
}

var ErrSubjectTooLarge = errors.New("mail subject is too large")

func ValidateSubject(subject string, r Rules) error {
	if len(subject) > r.MailSubjectBytes {
		return fmt.Errorf("%w: %d bytes, limit %d", ErrSubjectTooLarge, len(subject), r.MailSubjectBytes)
	}
	return nil
}

func (s MailSummary) fresh(mark uint64) []MailItem {
	var out []MailItem
	for _, m := range s.Unread {
		if m.ID > mark {
			out = append(out, m)
		}
	}
	return out
}

// ShownBy is s with the mail from each machine known by id shown by the name
// names gives for that id; names is asked only when there is such mail. Mail
// whose id names does not give keeps the name it was stored with.
func (s MailSummary) ShownBy(names func(ids []string) map[string]string) MailSummary {
	s.Unread = Renamed(s.Unread, func(m MailItem) string { return m.HostID },
		func(m MailItem, n string) MailItem { m.Host = n; return m }, names)
	return s
}

// Newest is the highest unread id, 0 when there is none.
func (s MailSummary) Newest() uint64 {
	var n uint64
	for _, m := range s.Unread {
		n = max(n, m.ID)
	}
	return n
}

// WakeAt is when a wake becomes due: the unannounced mail has waited
// MailGrace, and WakeGap has passed since the last wake. ok is false when
// there is nothing unannounced.
func WakeAt(s MailSummary, m Marks, r Rules) (at time.Time, ok bool) {
	fresh := s.fresh(m.NoticeMark)
	if len(fresh) == 0 {
		return time.Time{}, false
	}
	oldest := fresh[0].SentAt
	for _, f := range fresh {
		if f.SentAt.Before(oldest) {
			oldest = f.SentAt
		}
	}
	at = oldest.Add(r.MailGrace)
	if !m.LastWakeAt.IsZero() {
		if gap := m.LastWakeAt.Add(r.WakeGap); gap.After(at) {
			at = gap
		}
	}
	return at, true
}

func cleanName(s string, limit int) string {
	var b strings.Builder
	for _, c := range s {
		if b.Len() >= limit {
			break
		}
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			b.WriteRune(c)
		}
	}
	return b.String()
}

// WakeLine is the text typed to wake an idle agent. It is built from counts and
// sender labels only: mail is untrusted, and typing its text would make it a
// prompt.
func WakeLine(s MailSummary, r Rules) string {
	var names []string
	seen := map[string]bool{}
	for _, m := range s.Unread {
		n := SenderName(m.Sender, m.Host, m.HostID, r)
		if n == "" || seen[n] || len(names) >= r.WakeMaxSenders {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	count, noun, pron := len(s.Unread), "messages", "them"
	if count == 1 {
		noun, pron = "message", "it"
	}
	line := fmt.Sprintf("You have %d unread %s", count, noun)
	if len(names) > 0 {
		line += " from " + strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s. Read %s with: %s", line, pron, r.ReadCommand)
}

// Released is the marks after a stalled entry was removed at now.
func (m Marks) Released(now time.Time) Marks {
	m.ReleasedAt = now
	return m
}

// Typed is the marks after t was typed into the pane at now. Only a wake
// announces mail; a queue entry leaves the notice to the in-turn hook.
func (m Marks) Typed(t Typing, s MailSummary, now time.Time) Marks {
	m.LastTypedAt = now
	if t.Kind == TypeWake {
		m.LastWakeAt = now
		m.NoticeMark = max(m.NoticeMark, s.Newest())
	}
	return m
}
