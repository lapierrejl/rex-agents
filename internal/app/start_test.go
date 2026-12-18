package app_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var self = backend.PaneRef{Host: "local", Session: "session:s", Pane: "block:orch"}

// newPanes is a fake backend whose new panes show a status and a screen
// from their first look, or have already exited.
type newPanes struct {
	*fake.Fake
	status *backend.StatusRecord
	screen backend.Screen
	exit   bool
}

func (n *newPanes) CreatePane(ctx context.Context, spec backend.PaneSpec) (backend.PaneRef, error) {
	ref, err := n.Fake.CreatePane(ctx, spec)
	if err != nil {
		return ref, err
	}
	n.SetStatus(ref, n.status)
	n.SetScreen(ref, n.screen)
	if n.exit {
		return ref, n.ClosePane(ctx, ref)
	}
	return ref, nil
}

func screenFile(t *testing.T, name string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile("../backend/rex/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

func starter(t *testing.T, be backend.Backend) app.Starter {
	t.Helper()
	cfg := config.Defaults()
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	return app.Starter{
		Backend: be, Adapters: reg, Clock: clk,
		Dialogs: &app.Dialogs{
			Backend: be, Adapters: reg, Clock: clk, Marks: memory.NewMarks(),
			Lock: func(context.Context, string) (func(), error) { return func() {}, nil },
		},
		Tab: "agents", Timeout: time.Minute, Poll: time.Second,
		Environ: func() []string { return nil },
	}
}

func TestStartOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status *backend.StatusRecord
		screen func(*testing.T) backend.Screen
		exit   bool
		want   string
	}{
		{"ready", &backend.StatusRecord{App: "claude-code", State: "idle"}, func(t *testing.T) backend.Screen { return screenFile(t, "claude_ready.vt") }, false, app.OutcomeReady},
		{"trust dialog, nothing answers it", &backend.StatusRecord{App: "claude-code", State: "blocked"}, func(t *testing.T) backend.Screen { return screenFile(t, "claude_trust.vt") }, false, app.OutcomeTrustPrompt},
		{"login screen", nil, func(*testing.T) backend.Screen { return rex.ParseVT("Not logged in") }, false, app.OutcomeNotLoggedIn},
		{"exits at once", &backend.StatusRecord{App: "claude-code", State: "idle"}, func(t *testing.T) backend.Screen { return screenFile(t, "claude_ready.vt") }, true, app.OutcomeExited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			be := &newPanes{Fake: fake.New(), status: tc.status, screen: tc.screen(t), exit: tc.exit}
			be.AddPane(self, "orch", 1)
			be.SetSelf(self)
			res, err := starter(t, be).Start(context.Background(), app.StartRequest{Harness: "claude", Name: "CE-1", Cwd: "/w", Flags: app.ConfiguredFlags{}})
			if err != nil || res.Outcome != tc.want {
				t.Fatalf("outcome %q, err %v, want %q", res.Outcome, err, tc.want)
			}
			if res.Session != self.Session || res.Pane == "" {
				t.Fatalf("%+v", res)
			}
		})
	}
}

func TestStartRefusesBeforeCreatingAPane(t *testing.T) {
	be := &newPanes{Fake: fake.New()}
	_, err := starter(t, be).Start(context.Background(), app.StartRequest{Harness: "cursor", Name: "x", Cwd: "/w", Flags: app.ConfiguredFlags{}})
	var unknown *app.UnknownHarnessError
	if !errors.As(err, &unknown) || unknown.Name != "cursor" || len(unknown.Known) != 3 {
		t.Fatalf("%v", err)
	}
	_, err = starter(t, be).Start(context.Background(), app.StartRequest{Harness: "claude", Name: "x", Cwd: "/w", Flags: app.ConfiguredFlags{}})
	if !errors.Is(err, app.ErrNotInPane) {
		t.Fatalf("%v", err)
	}
	if panes, _ := be.ListPanes(context.Background()); len(panes) != 0 {
		t.Fatalf("a refused start created %v", panes)
	}
}
