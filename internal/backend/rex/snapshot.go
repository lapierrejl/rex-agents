package rex

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

//go:embed snapshot.lua
var snapshotScript string

type snapshotPane struct {
	Session      string   `json:"session_id"`
	SessionLabel string   `json:"session_label"`
	Tab          string   `json:"tab_id"`
	TabLabel     string   `json:"tab_label"`
	Pane         string   `json:"pane"`
	Label        string   `json:"label"`
	Title        string   `json:"title"`
	Rows         int      `json:"rows"`
	Screen       string   `json:"screen"`
	TooLarge     bool     `json:"too_large"`
	Records      records  `json:"records"`
	Foreground   *process `json:"foreground"`
}

type process struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

// records also reads {}, which is how Lua encodes an empty list.
type records []record

func (r *records) UnmarshalJSON(b []byte) error {
	if string(b) == "{}" {
		return nil
	}
	return json.Unmarshal(b, (*[]record)(r))
}

// Snapshot reads the panes with one `rex do` script, so a machine far away
// costs one round of calls on its own server.
func (b *Backend) Snapshot(ctx context.Context, pane string) (backend.Snapshot, error) {
	read, err := b.snapshotPanes(ctx, pane)
	if err != nil {
		return backend.Snapshot{}, err
	}
	panes := read.Panes
	snaps := make([]backend.PaneSnapshot, 0, len(panes))
	for _, p := range panes {
		s, err := b.toSnapshot(ctx, p)
		if errors.Is(err, backend.ErrNoPane) {
			continue
		}
		if err != nil {
			return backend.Snapshot{}, err
		}
		snaps = append(snaps, s)
	}
	if pane != "" && len(snaps) == 0 {
		return backend.Snapshot{}, fmt.Errorf("%w: %q", backend.ErrNoPane, pane)
	}
	return backend.Snapshot{Server: read.Server, Panes: snaps}, nil
}

// snapshotRead is what the script answered: the server's ids and its panes.
type snapshotRead struct {
	Server backend.ServerID
	Panes  []snapshotPane
}

// snapshotPanes runs the snapshot script for pane, or for every pane.
func (b *Backend) snapshotPanes(ctx context.Context, pane string) (snapshotRead, error) {
	args := map[string]any{"never_type": b.opt.Urgent}
	if pane != "" {
		args["pane"] = pane
	}
	enc, err := json.Marshal(args)
	if err != nil {
		return snapshotRead{}, err
	}
	out, err := b.call(ctx, snapshotScript, "do", "-", "--json", "--args", string(enc))
	if err != nil {
		return snapshotRead{}, err
	}
	var res struct {
		Panes  json.RawMessage `json:"panes"`
		Server struct {
			Host     string `json:"host_id"`
			Instance string `json:"instance_id"`
		} `json:"server"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return snapshotRead{}, fmt.Errorf("rex do: unreadable output: %w", err)
	}
	read := snapshotRead{Server: backend.ServerID{Host: res.Server.Host, Instance: res.Server.Instance}}
	if len(res.Panes) > 0 && string(res.Panes) != "{}" {
		if err := json.Unmarshal(res.Panes, &read.Panes); err != nil {
			return snapshotRead{}, fmt.Errorf("rex do: unreadable panes: %w", err)
		}
	}
	return read, nil
}

// toSnapshot is one pane of the script's answer; a pane too large to carry
// is read again, ErrNoPane when it is gone by then.
func (b *Backend) toSnapshot(ctx context.Context, p snapshotPane) (backend.PaneSnapshot, error) {
	s := backend.PaneSnapshot{
		PaneInfo: backend.PaneInfo{
			Ref:   backend.PaneRef{Host: host, Session: p.Session, Pane: p.Pane},
			Label: p.Label, TabLabel: p.TabLabel,
		},
		TabID: p.Tab, SessionLabel: p.SessionLabel, Title: p.Title, Status: b.pick(p.Records),
	}
	if p.Foreground != nil {
		s.FgPID, s.FgName, s.Cwd = p.Foreground.PID, p.Foreground.Name, p.Foreground.Cwd
	}
	switch {
	case p.TooLarge:
		var err error
		// The screen is read before the record, as in the script.
		if s.Screen, err = b.Capture(ctx, s.Ref); err == nil {
			s.Status, err = b.Status(ctx, s.Ref)
		}
		return s, err
	case p.Screen != "":
		s.Screen = ParseVT(p.Screen).Tail(p.Rows)
	}
	return s, nil
}

// serverRunner sends every call to one server.
type serverRunner struct {
	Runner
	server string
}

func (r serverRunner) Run(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	return r.Runner.Run(ctx, stdin, append([]string{"-S", r.server}, args...)...)
}

func (r serverRunner) Stream(ctx context.Context, args ...string) (Stream, error) {
	return r.Runner.Stream(ctx, append([]string{"-S", r.server}, args...)...)
}

// Server is a backend for another machine's Rex server, reached with -S. It
// has no pane of its own and remembers no tabs.
func (b *Backend) Server(server string) backend.Backend {
	opt := b.opt
	opt.Tabs = NoTabs{}
	far := New(serverRunner{b.run, server}, opt, func(string) string { return "" })
	far.server = server
	return far
}

var _ backend.Servers = (*Backend)(nil)
