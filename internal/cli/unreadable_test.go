package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// partQueue is a queue with a pane it cannot read.
type partQueue struct{ *memory.Queue }

func (q partQueue) ListAll(ctx context.Context) ([]store.PaneEntry, error) {
	all, _ := q.Queue.ListAll(ctx)
	return all, fmt.Errorf("%w: /state/panes/x/queue.json", store.ErrUnreadablePane)
}

func TestQueueLsPrintsTheReadableEntriesAndWarnsOfTheRest(t *testing.T) {
	r := newRig(t)
	if _, err := r.queue.Add(context.Background(), self, core.Entry{Text: "still here"}); err != nil {
		t.Fatal(err)
	}
	var errw bytes.Buffer
	r.deps.Queue, r.errw = partQueue{r.queue}, &errw
	got := r.run("queue", "ls", "--json")
	if got.err != nil {
		t.Fatal(got.err)
	}
	if rows := decode(t, got.out)["entries"].([]any); len(rows) != 1 {
		t.Fatalf("stdout %q", got.out)
	}
	if !strings.Contains(errw.String(), "rex-agents: unreadable pane: /state/panes/x/queue.json") {
		t.Fatalf("stderr %q", errw.String())
	}
}
