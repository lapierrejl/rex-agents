package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func registry(t *testing.T) *agent.Registry {
	t.Helper()
	reg, err := agent.NewRegistry(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestScreenBlocked(t *testing.T) {
	trust, trustRec := dialog(t, "claude_trust")
	ordinary, _ := dialog(t, "claude_input_firstempty")
	blocked := &backend.StatusRecord{App: "claude-code", State: "blocked"}
	for _, tc := range []struct {
		name   string
		screen backend.Screen
		rec    *backend.StatusRecord
		want   bool
	}{
		{"login", rex.ParseVT("Welcome\r\nNot logged in · Run /login\r\n"), blocked, true},
		{"trust", trust, trustRec, true},
		{"ordinary", ordinary, blocked, false},
	} {
		be := fake.New()
		be.AddPane(pane, "worker", 1)
		be.SetStatus(pane, tc.rec)
		be.SetScreen(pane, tc.screen)
		got, err := ScreenBlocked(context.Background(), be, registry(t), pane)
		if err != nil || got != tc.want {
			t.Errorf("%s: %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
}

func TestListAgentsWithNoRowsIsAnEmptyJSONList(t *testing.T) {
	be := fake.New()
	be.AddPane(pane, "shell", 1)
	rows, err := Lister{Backend: be, Adapters: registry(t), Counts: Uncounted{}}.List(context.Background(), Reporting)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(rows); string(b) != "[]" {
		t.Fatalf("%s", b)
	}
}

func TestPeekInputReadsTheInputBoxOfAnAdaptedPane(t *testing.T) {
	ctx := context.Background()
	typed := backend.PaneRef{Host: "local", Session: "s", Pane: "block:typed"}
	plain := backend.PaneRef{Host: "local", Session: "s", Pane: "block:plain"}
	other := backend.PaneRef{Host: "local", Session: "s", Pane: "block:other"}
	be := fake.New()
	for _, p := range []backend.PaneRef{typed, plain, other} {
		be.AddPane(p, p.Pane, 7)
		be.SetScreen(p, screenFixture(t, "../backend/rex/testdata/claude_typed.vt"))
	}
	be.SetStatus(typed, &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 7})
	be.SetStatus(plain, &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 7})
	be.SetScreen(plain, rex.ParseVT("no prompt here\r\n"))
	be.SetStatus(other, &backend.StatusRecord{App: "fake-orchestrator", State: "idle", OwnerPID: 7})
	if got, err := PeekInput(ctx, be, registry(t), typed); err != nil || got != (Input{Typed: "half typed"}) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := PeekInput(ctx, be, registry(t), plain); err == nil || err.Error() != "no input box found for claude" {
		t.Fatalf("no input box: %v", err)
	}
	if _, err := PeekInput(ctx, be, registry(t), other); err == nil || err.Error() != "no adapter for the program in this pane" {
		t.Fatalf("no adapter: %v", err)
	}
}

func TestDraftHintHoldsOnlyWhereAnInputBoxRuleFindsNoBox(t *testing.T) {
	ctx := context.Background()
	noRule := config.Defaults()
	claude := noRule.Agents["claude"]
	claude.Screen.FaintInput = false
	noRule.Agents["claude"] = claude
	unguarded, err := agent.NewRegistry(noRule)
	if err != nil {
		t.Fatal(err)
	}
	be := fake.New()
	be.AddPane(pane, "worker", 7)
	be.SetStatus(pane, &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 7})
	be.SetScreen(pane, rex.ParseVT("no prompt here\r\n"))
	for _, tc := range []struct {
		name  string
		reg   *agent.Registry
		draft bool
	}{
		{"rule finds no box", registry(t), true},
		{"no usable rule", unguarded, false},
	} {
		generic, draft, err := DraftHint(ctx, be, tc.reg, pane, &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 7})
		if err != nil || generic || draft != tc.draft {
			t.Errorf("%s: generic %v, draft %v, %v; want draft %v", tc.name, generic, draft, err, tc.draft)
		}
	}
}
