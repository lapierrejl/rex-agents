package app

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/store"
)

// HeldRow is one held message as `outbox ls` shows it.
type HeldRow struct {
	Host      string     `json:"host"`
	HostID    string     `json:"host_id,omitempty"`
	ID        string     `json:"id"`
	Target    string     `json:"target"`
	Subject   string     `json:"subject"`
	HeldAt    time.Time  `json:"held_at"`
	Attempts  int        `json:"attempts"`
	LastTry   *time.Time `json:"last_try,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// HeldRows are the messages held in o, by file, each file's oldest first.
// Files go in order of the name their first message was addressed by, and
// for one name the mail held under it before the mail held by host id, the
// order a round sends them in.
func HeldRows(ctx context.Context, o store.Outbox) ([]HeldRow, error) {
	all, err := o.Held(ctx)
	if err != nil {
		return nil, err
	}
	files := make([]store.HeldFor, 0, len(all))
	for f := range all {
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b store.HeldFor) int {
		return cmp.Or(strings.Compare(all[a][0].Host, all[b][0].Host), byFile(a, b))
	})
	rows := []HeldRow{}
	for _, f := range files {
		for _, m := range all[f] {
			rows = append(rows, heldRow(m))
		}
	}
	return rows, nil
}

// byFile orders named files before by-id ones, each by its key.
func byFile(a, b store.HeldFor) int {
	_, aByID := a.ID()
	_, bByID := b.ID()
	if aByID != bByID {
		if aByID {
			return 1
		}
		return -1
	}
	return strings.Compare(a.String(), b.String())
}

func heldRow(m store.HeldMail) HeldRow {
	id, _ := m.For.ID()
	r := HeldRow{Host: m.Host, HostID: id, ID: m.ID, Target: m.Target, Subject: m.Subject, HeldAt: m.HeldAt, Attempts: m.Attempts, LastError: m.LastError}
	if !m.LastTry.IsZero() {
		t := m.LastTry
		r.LastTry = &t
	}
	return r
}
