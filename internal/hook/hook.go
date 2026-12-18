// Package hook is the in-turn notice: a harness hook asks whether the pane has
// mail it has not been told about, and answers with the harness's add-context
// JSON. It must be cheap, since it runs on every tool call.
package hook

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
)

type Hook struct {
	Backend  backend.Backend
	Adapters *agent.Registry
	Mail     store.MailStore
	Marks    store.MarkStore
	Clock    clock.Clock
	Rules    core.Rules
	// PayloadBytes is limits.hook_payload_bytes: how much of the hook payload
	// is read and thrown away.
	PayloadBytes int
	// Names is this machine's name now for each of the machines with these
	// host ids that it can name, as remote.Directory.Names gives it.
	Names func(ctx context.Context, ids []string) map[string]string
}

// turnEdge records the turn boundary the event marks, for a harness whose
// turn end Rex cannot see. A turn-end event stamps TurnEndedAt; any other event
// stamps TurnStartedAt, and only when the turn is marked ended, so the common
// call writes nothing.
func (h Hook) turnEdge(ctx context.Context, ad *agent.Adapter, event string, self backend.PaneRef) error {
	if ad.EndsTurn(event) {
		return h.Marks.Update(ctx, self, func(m core.Marks) (core.Marks, error) {
			m.TurnEndedAt = h.Clock.Now()
			return m, nil
		})
	}
	m, err := h.Marks.Get(ctx, self)
	if err != nil || !m.TurnEnded() {
		return err
	}
	return h.Marks.Update(ctx, self, func(m core.Marks) (core.Marks, error) {
		if m.TurnEnded() {
			// Never earlier than the end, even if the clock stepped back.
			m.TurnStartedAt = h.Clock.Now()
			if floor := m.TurnEndedAt.Add(time.Nanosecond); m.TurnStartedAt.Before(floor) {
				m.TurnStartedAt = floor
			}
		}
		return m, nil
	})
}

// Run answers one hook call. The returned bytes are what to print: nil means
// print nothing. The payload is read to its end so the harness never sees a
// broken pipe; nothing in it is needed. The only Rex call is resolving the
// caller's own pane, and a caller outside a pane gets nothing.
func (h Hook) Run(ctx context.Context, harness, event string, payload io.Reader) ([]byte, error) {
	if payload != nil {
		drained := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(payload, int64(h.PayloadBytes)))
			close(drained)
		}()
		select {
		case <-drained:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	ad, ok := h.Adapters.ByName(harness)
	if !ok {
		return nil, nil
	}
	self, ok, err := h.Backend.Self(ctx)
	if err != nil || !ok {
		return nil, err
	}
	// A failed start stamp still lets the mail notice through; a failed end
	// stamp leaves nothing else to do.
	if err := h.turnEdge(ctx, ad, event, self); ad.EndsTurn(event) {
		return nil, err
	}
	sum, err := h.Mail.Summary(ctx, self)
	if err != nil || len(sum.Unread) == 0 {
		return nil, err
	}
	marks, err := h.Marks.Get(ctx, self)
	if err != nil || sum.Newest() <= marks.NoticeMark {
		return nil, err
	}
	sum = sum.ShownBy(func(ids []string) map[string]string { return h.Names(ctx, ids) })
	out, err := ad.HookOutput(event, core.WakeLine(sum, h.Rules))
	if errors.Is(err, agent.ErrNoHook) || errors.Is(err, agent.ErrHookEvent) {
		return nil, nil // this harness cannot take an in-turn notice here
	}
	if err != nil {
		return nil, err
	}
	// Under the marks' lock: a wake typed since the read has announced it too.
	announced := false
	err = h.Marks.Update(ctx, self, func(m core.Marks) (core.Marks, error) {
		if sum.Newest() > m.NoticeMark {
			m.NoticeMark, announced = sum.Newest(), true
		}
		return m, nil
	})
	if err != nil || !announced {
		return nil, err
	}
	return out, nil
}
