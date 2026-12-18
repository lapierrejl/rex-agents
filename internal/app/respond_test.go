package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
)

// changing moves to another prompt between Respond's two reads: from the
// second capture on, it shows second and reports rec.
type changing struct {
	*fake.Fake
	second backend.Screen
	rec    *backend.StatusRecord
	reads  int
}

func (c *changing) Status(ctx context.Context, ref backend.PaneRef) (*backend.StatusRecord, error) {
	if c.reads > 1 {
		return c.rec, nil
	}
	return c.Fake.Status(ctx, ref)
}

func (c *changing) Capture(ctx context.Context, ref backend.PaneRef) (backend.Screen, error) {
	c.reads++
	if c.reads > 1 {
		return c.second, nil
	}
	return c.Fake.Capture(ctx, ref)
}

func TestRespondPressesNothingAndSaysWhyWhenAGateFails(t *testing.T) {
	cfg := config.Defaults()
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	asking, askingRec := dialog(t, "claude_permission")
	other, _ := dialog(t, "claude_permission2")
	ad, _ := reg.ByName("claude")
	p, ok := ad.Prompt(askingRec, asking)
	if !ok {
		t.Fatal("the fixture shows no prompt")
	}
	later := *askingRec
	later.UpdatedAt = askingRec.UpdatedAt.Add(time.Second)
	idle := &backend.StatusRecord{App: "claude-code", State: "idle"}
	unadapted := &backend.StatusRecord{App: "not-an-agent", State: "blocked"}
	for _, tc := range []struct {
		name   string
		rec    *backend.StatusRecord
		screen backend.Screen
		then   *changing
		prompt string
		option int
		want   RefusalKind
	}{
		{"no adapter", unadapted, asking, nil, p.ID, 1, NoAdapter},
		{"not waiting", idle, asking, nil, p.ID, 1, NotWaiting},
		{"no prompt", askingRec, screenFixture(t, "../backend/rex/testdata/claude_ready.vt"), nil, p.ID, 1, NoPrompt},
		{"other prompt", askingRec, asking, nil, "not-this-one", 1, OtherPrompt},
		{"no such option", askingRec, asking, nil, p.ID, 99, NoOption},
		{"changed before the first key", askingRec, asking, &changing{second: other, rec: askingRec}, p.ID, 1, PromptChanged},
		{"another prompt that looks the same", &later, asking, nil, p.ID, 1, OtherPrompt},
		{"replaced by one that looks the same before the first key", askingRec, asking, &changing{second: asking, rec: &later}, p.ID, 1, PromptChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fake.New()
			f.AddPane(pane, "worker", 1)
			f.SetStatus(pane, tc.rec)
			f.SetScreen(pane, tc.screen)
			var be backend.Backend = f
			if tc.then != nil {
				tc.then.Fake = f
				be = tc.then
			}
			r := Responder{Backend: be, Adapters: reg, Rules: cfg.Rules(), Reader: DirectReader{be, reg}, Dialogs: unlocked()}
			_, _, err := r.Respond(context.Background(), pane, tc.prompt, tc.option)
			var refusal *Refusal
			if !errors.As(err, &refusal) || refusal.Kind != tc.want {
				t.Fatalf("err %v, want refusal %d", err, tc.want)
			}
			if keys := f.SentKeys(); len(keys) != 0 {
				t.Fatalf("pressed %v", keys)
			}
		})
	}
}

func TestClosePaneDropsNothingWhenTheCloseFails(t *testing.T) {
	f := fake.New()
	dropped := 0
	onClosed := func(context.Context, backend.PaneRef) error { dropped++; return nil }
	if err := ClosePane(context.Background(), f, pane, onClosed); !errors.Is(err, backend.ErrNoPane) {
		t.Fatalf("closing a pane that is not there: %v", err)
	}
	if dropped != 0 {
		t.Fatal("what is kept for a pane was dropped though the pane did not close")
	}
}
