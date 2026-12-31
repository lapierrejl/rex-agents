package wire

import (
	"context"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/deliver"
)

// Hints is deliver.Deliverer.Hints: what the adapter reads off the pane.
func Hints(r *agent.Registry, be backend.Backend) func(context.Context, backend.PaneRef, *backend.StatusRecord) (deliver.Hints, error) {
	return func(ctx context.Context, p backend.PaneRef, rec *backend.StatusRecord) (deliver.Hints, error) {
		generic, draft, err := app.DraftHint(ctx, be, r, p, rec)
		return deliver.Hints{Generic: generic, Draft: draft}, err
	}
}

// Submit is deliver.Deliverer.Submit, from the adapters.
func Submit(r *agent.Registry, be backend.Backend) deliver.Submit {
	return deliver.Submit{
		Delay: func(ctx context.Context, p backend.PaneRef) (time.Duration, error) {
			a, _, _, err := app.AdapterFor(ctx, be, r, p)
			if err != nil {
				return 0, err
			}
			return a.SubmitDelay(), nil
		},
		ScreenBlocked: func(ctx context.Context, p backend.PaneRef) (bool, error) {
			return app.ScreenBlocked(ctx, be, r, p)
		},
	}
}
