//go:build unix

package file

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
)

const auditFile = "audit.jsonl"

// Typing is one line of audit.jsonl: text typed into a pane, with the state
// read just before and the gate's verdict.
type Typing struct {
	At          time.Time
	Pane        backend.PaneRef
	Action      string // "type" for a queue entry, "wake" for a mail wake, "taken", "stalled" or "unstalled" for a gate verdict, "stall_mail_skipped" or "stall_mail_failed" for a stall mail to another machine not sent, "mail_held", "mail_delivered", "mail_refused" or "mail_dropped" for held mail
	EntryID     string
	StateBefore core.State
	Verdict     string
	// Detail is why held mail was held, refused or dropped.
	Detail string
	// HostID is the host id of the machine held mail is held for by id.
	HostID string
}

type typingJSON struct {
	Version     int        `json:"version"`
	At          time.Time  `json:"at"`
	Pane        paneJSON   `json:"pane"`
	Action      string     `json:"action"`
	EntryID     string     `json:"entry_id,omitempty"`
	StateBefore core.State `json:"state_before"`
	Verdict     string     `json:"verdict,omitempty"`
	Detail      string     `json:"detail,omitempty"`
	HostID      string     `json:"host_id,omitempty"`
}

// Audit appends one line. Records from several processes never interleave.
func (s *Store) Audit(ctx context.Context, t Typing) error {
	line, err := json.Marshal(typingJSON{Version, t.At, toJSON(t.Pane), t.Action, t.EntryID, t.StateBefore, t.Verdict, t.Detail, t.HostID})
	if err != nil {
		return err
	}
	return s.rootLocked(ctx, func() error {
		f, err := os.OpenFile(filepath.Join(s.o.Dir, auditFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, fileMode)
		if err != nil {
			return err
		}
		_, werr := f.Write(append(line, '\n'))
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		return werr
	})
}
