package deliver_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// failingList is a queue whose ListAll also fails with err.
type failingList struct {
	*memory.Queue
	err error
}

func (f failingList) ListAll(ctx context.Context) ([]store.PaneEntry, error) {
	all, _ := f.Queue.ListAll(ctx)
	return all, f.err
}

func TestRecoveryStallsWhatItCanReadAndLogsTheRest(t *testing.T) {
	r := newRig(t)
	r.status("idle")
	e := r.enqueue("go")
	if err := r.queue.Update(ctx, e.MarkTyped(r.clock.Now())); err != nil {
		t.Fatal(err)
	}
	var logged []string
	r.d.Logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	r.d.Queue = failingList{r.queue, fmt.Errorf("%w: /state/panes/x/queue.json", store.ErrUnreadablePane)}

	if err := r.d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.entryState(e.ID); got != core.EntryStalled {
		t.Fatalf("entry is %q", got)
	}
	if !strings.Contains(strings.Join(logged, "\n"), "/state/panes/x/queue.json") {
		t.Fatalf("logged %q", logged)
	}

	// Any other failure still stops the start.
	broken := errors.New("broken")
	r.d.Queue = failingList{r.queue, broken}
	if err := r.d.Recover(ctx); !errors.Is(err, broken) {
		t.Fatalf("recover = %v", err)
	}
}
