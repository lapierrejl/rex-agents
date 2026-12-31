package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

type appConn struct {
	ID    string `json:"client_id"`
	State string `json:"connection_state"`
	Info  struct {
		Label    string `json:"label"`
		Platform string `json:"platform"`
		Version  string `json:"version"`
	} `json:"info"`
	Principal principal `json:"principal"`
}

type principal struct {
	Transport string `json:"transport"`
	Node      string `json:"node"`
}

// Show asks this machine's Rex app, as a client of this server, to select the
// tab. Rex's own errors are returned as Rex worded them.
func (b *Backend) Show(ctx context.Context, p backend.PaneRef, tabID string, wait time.Duration) error {
	conns, err := b.ownApp(ctx)
	if err != nil {
		return err
	}
	for _, c := range conns {
		params, err := json.Marshal(map[string]any{
			"client_id": c.ID, "action": "session.select", "origin": "api", "timeout_ms": wait.Milliseconds(),
			"args": map[string]string{"session_id": p.Session, "window_id": tabID},
		})
		if err != nil {
			return err
		}
		// Not b.call: a not_found here is the app's answer, not a closed pane.
		_, err = b.run.Run(ctx, "", "api", "call", "client.perform", string(params))
		if err == nil {
			return nil
		}
		// One app holds several connections and only one has the window. Any
		// other failure, a timeout included, may follow a switch that happened.
		if !strings.Contains(err.Error(), "code=not_supported") {
			if errors.Is(err, context.DeadlineExceeded) {
				return errors.New("the Rex app did not switch: it did not answer")
			}
			var x *ExitError
			if errors.As(err, &x) {
				// Without the command line, which would bury Rex's words.
				said := strings.TrimSpace(x.Stderr)
				if said == "" {
					said = "it did not answer"
				}
				return fmt.Errorf("the Rex app did not switch: %s", said)
			}
			return fmt.Errorf("the Rex app did not switch: %w", err)
		}
	}
	return fmt.Errorf("none of the Rex app's %d connections could switch sessions (not_supported)", len(conns))
}

// ownApp is the connections of the one Rex app on this machine: on this
// machine's server the apps on its unix socket, on another the apps from the
// Tailscale device that server sees us as.
func (b *Backend) ownApp(ctx context.Context) ([]appConn, error) {
	mine := func(c appConn) bool { return c.Principal.Transport == "unix" }
	if b.server != "" {
		var me struct {
			Principal principal `json:"principal"`
		}
		if err := b.json(ctx, &me, "api", "call", "server.whoami"); err != nil {
			return nil, err
		}
		node := me.Principal.Node
		if node == "" {
			return nil, fmt.Errorf("that Rex server does not see this machine as a Tailscale device, so it cannot tell which app is yours")
		}
		mine = func(c appConn) bool { return c.Principal.Node == node }
	}
	var list struct {
		Clients []appConn `json:"clients"`
	}
	if err := b.json(ctx, &list, "api", "call", "client.list", `{"kinds":["app"]}`); err != nil {
		return nil, err
	}
	var conns []appConn
	var apps []string
	for _, c := range list.Clients {
		if !mine(c) || c.State == "lost" {
			continue
		}
		conns = append(conns, c)
		if name := strings.Join(strings.Fields(c.Info.Label+" "+c.Info.Platform+" "+c.Info.Version), " "); !slices.Contains(apps, name) {
			apps = append(apps, name)
		}
	}
	switch {
	case len(conns) == 0:
		return nil, fmt.Errorf("no Rex app on this machine is connected to that Rex server")
	case len(apps) > 1:
		return nil, fmt.Errorf("more than one Rex app on this machine could show it (%s), so none was asked", strings.Join(apps, "; "))
	}
	return conns, nil
}
