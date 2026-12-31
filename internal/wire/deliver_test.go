package wire_test

import (
	"context"
	"os"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/wire"
)

var ctx = context.Background()
var p = backend.PaneRef{Host: "local", Session: "s", Pane: "p"}

// Screens are recorded from real harnesses (backend/rex/testdata).
func screen(t *testing.T, name string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile("../backend/rex/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

func registry(t *testing.T) *agent.Registry {
	t.Helper()
	r, err := agent.NewRegistry(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func paneWith(t *testing.T, app, state, file string) *fake.Fake {
	t.Helper()
	be := fake.New()
	be.AddPane(p, "w", 1)
	be.SetStatus(p, &backend.StatusRecord{State: state, App: app, OwnerPID: 1})
	be.SetScreen(p, screen(t, file))
	return be
}

func TestHintsDraftIsTypedTextNotTheSuggestion(t *testing.T) {
	r := registry(t)
	for _, tc := range []struct {
		file  string
		draft bool
	}{{"claude_ready.vt", false}, {"claude_typed.vt", true}} {
		h, err := wire.Hints(r, paneWith(t, "claude-code", "idle", tc.file))(ctx, p, &backend.StatusRecord{App: "claude-code"})
		if err != nil || h.Draft != tc.draft || h.Generic {
			t.Errorf("%s: %+v %v", tc.file, h, err)
		}
	}
}

func TestHintsGenericForAnUnadaptedProgram(t *testing.T) {
	h, err := wire.Hints(registry(t), paneWith(t, "fake-orchestrator", "idle", "claude_typed.vt"))(ctx, p, &backend.StatusRecord{App: "fake-orchestrator"})
	if err != nil || !h.Generic || h.Draft {
		t.Fatalf("%+v %v", h, err)
	}
}

func TestSubmitScreenBlockedOnTheTrustDialog(t *testing.T) {
	r := registry(t)
	blocked, err := wire.Submit(r, paneWith(t, "claude-code", "blocked", "claude_trust.vt")).ScreenBlocked(ctx, p)
	if err != nil || !blocked {
		t.Fatalf("%v %v", blocked, err)
	}
	blocked, _ = wire.Submit(r, paneWith(t, "claude-code", "idle", "claude_ready.vt")).ScreenBlocked(ctx, p)
	if blocked {
		t.Fatal("a ready pane is not blocked")
	}
}
