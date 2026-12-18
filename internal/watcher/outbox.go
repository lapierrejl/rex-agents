package watcher

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Outbox is the held mail the watcher retries.
type Outbox interface {
	// Held are the files with mail held in them.
	Held(ctx context.Context) ([]store.HeldFor, error)
	// Round tries the mail held in one file.
	Round(ctx context.Context, f store.HeldFor) (outbox.RoundResult, error)
}

// outboxLoop looks for held mail every OutboxRetry and gives each file with
// some its own retry loop, so a machine that hangs never delays another.
func (w *Watcher) outboxLoop(ctx context.Context) {
	defer w.wg.Done()
	var mu sync.Mutex
	running := map[store.HeldFor]bool{}
	var hosts sync.WaitGroup
	defer hosts.Wait()
	for {
		held, err := w.o.Outbox.Held(ctx)
		if err != nil {
			w.o.Log("outbox: %v", err)
		}
		slices.SortFunc(held, func(a, b store.HeldFor) int { return strings.Compare(a.String(), b.String()) })
		for _, h := range held {
			mu.Lock()
			busy := running[h]
			running[h] = true
			mu.Unlock()
			if busy {
				continue
			}
			hosts.Add(1)
			go func() {
				defer hosts.Done()
				w.retryHost(ctx, h)
				mu.Lock()
				delete(running, h)
				mu.Unlock()
			}()
		}
		if clock.Sleep(ctx, w.o.Clock, w.o.OutboxRetry) != nil {
			return
		}
	}
}

// retryHost runs rounds for f until one leaves nothing held in it. The delay
// between rounds starts at OutboxRetry and doubles up to OutboxRetryMax after
// each round the machine did not answer; a round it answered at all starts it
// again, and one that only waited behind other mail keeps it. The next scan
// starts a file whose mail was held since its loop ended.
func (w *Watcher) retryHost(ctx context.Context, f store.HeldFor) {
	delay := w.o.OutboxRetry
	for {
		res, err := w.o.Outbox.Round(ctx, f)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			w.o.Log("outbox %s: %v", f, err)
		}
		if res.Left == 0 && err == nil {
			return
		}
		if res.Outcome == outbox.Answered {
			delay = w.o.OutboxRetry
		}
		if clock.Sleep(ctx, w.o.Clock, delay) != nil {
			return
		}
		if res.Outcome == outbox.Unanswered {
			delay = min(2*delay, w.o.OutboxRetryMax)
		}
	}
}
