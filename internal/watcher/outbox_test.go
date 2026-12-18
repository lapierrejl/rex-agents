package watcher_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/watcher"
)

// hosts is an outbox whose hosts are up or down; a host that is up takes all
// its mail in one round. It records when each host's rounds ran.
type hosts struct {
	mu   sync.Mutex
	clk  *clock.Fake
	held map[string]bool
	down map[string]bool
	hang map[string]chan struct{}
	// partial makes the host's next round deliver some mail, then find the
	// host gone.
	partial map[string]bool
	// dropAll makes the host's rounds give up all its mail without a call.
	dropAll map[string]bool
	// waiting makes the host's rounds only wait behind other mail.
	waiting map[string]bool
	rounds  map[string][]time.Time
}

func newHosts(clk *clock.Fake) *hosts {
	return &hosts{clk: clk, held: map[string]bool{}, down: map[string]bool{}, hang: map[string]chan struct{}{}, partial: map[string]bool{},
		dropAll: map[string]bool{}, waiting: map[string]bool{}, rounds: map[string][]time.Time{}}
}

var _ watcher.Outbox = (*hosts)(nil)

func (h *hosts) Held(context.Context) ([]store.HeldFor, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []store.HeldFor
	for name, held := range h.held {
		if held {
			out = append(out, store.ForName(name))
		}
	}
	return out, nil
}

func (h *hosts) Round(ctx context.Context, f store.HeldFor) (outbox.RoundResult, error) {
	host, _ := f.Name()
	answered, left, err := h.round(ctx, host)
	switch {
	case h.isWaiting(host):
		return outbox.RoundResult{Left: left, Outcome: outbox.Waited}, err
	case answered:
		return outbox.RoundResult{Left: left, Outcome: outbox.Answered}, err
	}
	return outbox.RoundResult{Left: left, Outcome: outbox.Unanswered}, err
}

func (h *hosts) isWaiting(host string) bool { h.mu.Lock(); defer h.mu.Unlock(); return h.waiting[host] }

func (h *hosts) round(ctx context.Context, host string) (bool, int, error) {
	h.mu.Lock()
	h.rounds[host] = append(h.rounds[host], h.clk.Now())
	hang := h.hang[host]
	h.mu.Unlock()
	if hang != nil {
		select {
		case <-hang:
		case <-ctx.Done():
			return false, 1, ctx.Err()
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dropAll[host] {
		h.held[host] = false
		return false, 0, nil
	}
	if h.partial[host] {
		h.partial[host] = false
		return true, 1, nil
	}
	if h.down[host] {
		return false, 1, nil
	}
	h.held[host] = false
	return true, 0, nil
}

func (h *hosts) set(f func(*hosts)) { h.mu.Lock(); f(h); h.mu.Unlock() }

// gaps are the times between host's rounds.
func (h *hosts) gaps(host string) []time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []time.Duration
	for i := 1; i < len(h.rounds[host]); i++ {
		out = append(out, h.rounds[host][i].Sub(h.rounds[host][i-1]))
	}
	return out
}

func (h *hosts) count(host string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.rounds[host])
}

func newOutboxRig(t *testing.T) (*rig, *hosts) {
	r := newRig(t)
	h := newHosts(r.clk)
	o := r.opts()
	o.Outbox, o.OutboxRetry, o.OutboxRetryMax = h, r.cfg.Timing.OutboxRetry.Std(), r.cfg.Timing.OutboxRetryMax.Std()
	r.w = watcher.New(o)
	return r, h
}

// step moves the clock in 30s steps, letting the watcher's loops settle after
// each: every timer that fires is set again, so the count of pending timers
// comes back to what it was, unless a host's loop ended.
func (r *rig) step(n int, settled func() int) {
	r.t.Helper()
	for range n {
		r.advance(30 * time.Second)
		want := settled()
		eventually(r.t, "the outbox loops settle", func() bool { return r.clk.Pending() == want })
	}
}

func TestAnUnreachableHostsRoundsBackOffToTheMax(t *testing.T) {
	r, h := newOutboxRig(t)
	h.set(func(h *hosts) { h.held["mac"], h.down["mac"] = true, true })
	r.start()
	eventually(t, "the first round", func() bool { return h.count("mac") == 1 })
	quiet()
	steady := r.clk.Pending()
	r.step(35, func() int { return steady }) // 17m30s
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	if got := h.gaps("mac"); !slices.Equal(got, want) {
		t.Fatalf("gaps %v, want %v", got, want)
	}
}

func TestARoundThatIsAnsweredStartsTheDelayAgain(t *testing.T) {
	r, h := newOutboxRig(t)
	h.set(func(h *hosts) { h.held["mac"], h.down["mac"] = true, true })
	r.start()
	eventually(t, "the first round", func() bool { return h.count("mac") == 1 })
	quiet()
	steady := r.clk.Pending()
	r.step(7, func() int { return steady }) // rounds at 0, 30s, 1m30s, 3m30s
	if n := h.count("mac"); n != 4 {
		t.Fatalf("%d rounds", n)
	}
	h.set(func(h *hosts) { h.down["mac"] = false })
	r.step(7, func() int { return steady })
	r.step(1, func() int { return steady - 1 }) // answered at 7m30s: the host's loop ends
	if n := h.count("mac"); n != 5 {
		t.Fatalf("%d rounds after the host came back", n)
	}
	h.set(func(h *hosts) { h.held["mac"], h.down["mac"] = true, true })
	r.step(2, func() int { return steady }) // the next scan, then 30s on
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 30 * time.Second, 30 * time.Second}
	if got := h.gaps("mac"); !slices.Equal(got, want) {
		t.Fatalf("gaps %v, want %v", got, want)
	}
}

func TestAHostThatIsUpIsNotHeldUpByOneThatIsDownOrHangs(t *testing.T) {
	r, h := newOutboxRig(t)
	release := make(chan struct{})
	defer close(release)
	h.set(func(h *hosts) {
		h.held["mac"], h.down["mac"], h.hang["mac"] = true, true, release
		h.held["pc"] = true
	})
	r.start()
	eventually(t, "pc's first round", func() bool { return h.count("pc") == 1 })
	for i := range 3 {
		h.set(func(h *hosts) { h.held["pc"] = true })
		r.advance(30 * time.Second)
		eventually(t, "pc's next round", func() bool { return h.count("pc") == i+2 })
	}
	if n := h.count("mac"); n != 1 {
		t.Fatalf("mac had %d rounds while its first hung", n)
	}
}

func TestARoundThatDeliveredSomeMailStartsTheDelayAgain(t *testing.T) {
	r, h := newOutboxRig(t)
	h.set(func(h *hosts) { h.held["mac"], h.down["mac"] = true, true })
	r.start()
	eventually(t, "the first round", func() bool { return h.count("mac") == 1 })
	quiet()
	steady := r.clk.Pending()
	r.step(3, func() int { return steady }) // rounds at 0, 30s, 1m30s
	h.set(func(h *hosts) { h.partial["mac"] = true })
	r.step(4, func() int { return steady }) // 3m30s: delivers some, then the host is gone
	r.step(3, func() int { return steady }) // 4m, 4m30s
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 30 * time.Second, 30 * time.Second}
	if got := h.gaps("mac"); !slices.Equal(got, want) {
		t.Fatalf("gaps %v, want %v", got, want)
	}
}

func TestAHostsLoopEndsWhenARoundLeavesNothingHeld(t *testing.T) {
	r, h := newOutboxRig(t)
	h.set(func(h *hosts) { h.held["mac"], h.down["mac"] = true, true })
	r.start()
	eventually(t, "the first round", func() bool { return h.count("mac") == 1 })
	quiet()
	steady := r.clk.Pending()
	h.set(func(h *hosts) { h.dropAll["mac"] = true })
	r.step(1, func() int { return steady - 1 }) // every message dropped: no call, nothing left
	r.step(20, func() int { return steady - 1 })
	if n := h.count("mac"); n != 2 {
		t.Fatalf("%d rounds, want 2: none once nothing is held", n)
	}
}

func TestARoundThatOnlyWaitedKeepsTheDelay(t *testing.T) {
	r, h := newOutboxRig(t)
	h.set(func(h *hosts) { h.held["mac"], h.down["mac"], h.waiting["mac"] = true, true, true })
	r.start()
	eventually(t, "the first round", func() bool { return h.count("mac") == 1 })
	quiet()
	steady := r.clk.Pending()
	r.step(4, func() int { return steady })
	want := []time.Duration{30 * time.Second, 30 * time.Second, 30 * time.Second, 30 * time.Second}
	if got := h.gaps("mac"); !slices.Equal(got, want) {
		t.Fatalf("gaps %v, want %v", got, want)
	}
}
