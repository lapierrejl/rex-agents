package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// partQueue is a queue with a pane it cannot read: bad, when a test names it.
type partQueue struct {
	*memory.Queue
	bad backend.PaneKey
}

func (q partQueue) List(ctx context.Context, p backend.PaneRef) ([]core.Entry, error) {
	if p.Key() == q.bad {
		return nil, errors.New("queue.json: broken")
	}
	return q.Queue.List(ctx, p)
}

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
	r.deps.Queue, r.errw = partQueue{Queue: r.queue}, &errw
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

func TestQueueLsOfOnePaneAnswersForThatPaneAlone(t *testing.T) {
	bad := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:bad"}
	for _, flags := range [][]string{nil, {"--json"}} {
		r := newRig(t)
		r.be.AddPane(bad, "broken", 2)
		if _, err := r.queue.Add(context.Background(), self, core.Entry{Text: "still here"}); err != nil {
			t.Fatal(err)
		}
		var errw bytes.Buffer
		r.deps.Queue, r.errw = partQueue{r.queue, bad.Key()}, &errw

		var out bytes.Buffer
		r.w = &out
		got := r.run(append([]string{"queue", "ls", "-w", "broken"}, flags...)...)
		if got.err == nil || out.Len() != 0 {
			t.Errorf("%v unreadable pane: err %v, stdout %q", flags, got.err, out.String())
		}

		out.Reset()
		errw.Reset()
		got = r.run(append([]string{"queue", "ls", "-w", "orch"}, flags...)...)
		if got.err != nil || !strings.Contains(out.String(), "still here") || errw.Len() != 0 {
			t.Errorf("%v readable pane: err %v, stdout %q, stderr %q", flags, got.err, out.String(), errw.String())
		}
	}
}
