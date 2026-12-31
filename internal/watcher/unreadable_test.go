package watcher_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/watcher"
)

func TestAnUnreadablePaneDoesNotStopTheStart(t *testing.T) {
	r := newRig(t)
	gone := backend.PaneRef{Host: backend.LocalHost, Session: "s", Pane: "block:gone"}
	if _, err := r.mail.Send(bg, gone, store.Message{}); err != nil {
		t.Fatal(err)
	}
	o := r.opts()
	o.Known = func(context.Context) ([]backend.PaneRef, error) {
		return []backend.PaneRef{gone}, fmt.Errorf("%w: /state/panes/x", store.ErrUnreadablePane)
	}
	r.w = watcher.New(o)
	r.start()
	eventually(t, "the readable pane, gone from Rex, is closed", func() bool {
		sum, err := r.mail.Summary(bg, gone)
		return err == nil && sum.Closed
	})
}
