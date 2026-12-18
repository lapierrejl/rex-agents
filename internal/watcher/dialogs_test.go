package watcher_test

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/watcher"
)

func dialogScreen(t *testing.T, name string) backend.Screen {
	t.Helper()
	b, err := os.ReadFile("../agent/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return rex.ParseVT(string(b))
}

func pressed(r *rig, p backend.PaneRef) []string {
	var out []string
	for _, k := range r.be.SentKeys() {
		if k.Pane == p {
			out = append(out, k.Key)
		}
	}
	return out
}

// dialogRig is a rig whose p1 shows Claude's trust dialog and whose watcher
// answers dialogs; pressing the keys clears it.
func dialogRig(t *testing.T, trust string) *rig {
	return dialogRigWith(t, trust, true, 2)
}

// dialogRigWith: started says whether rex-agents started p1; clearAfter is
// the number of keys that clear the dialog (0: none does).
func dialogRigWith(t *testing.T, trust string, started bool, clearAfter int) *rig {
	r := newRigWith(t, func(c *config.Config) {
		a := c.Agents["claude"]
		a.Dialogs.Trust = trust
		c.Agents["claude"] = a
	})
	r.be.SetStatus(p1, &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: "permission", Msg: "trust this folder", OwnerPID: 100})
	r.be.SetScreen(p1, dialogScreen(t, "claude_trust.vt"))
	n := 0
	r.be.onKey = func(p backend.PaneRef) {
		if n++; clearAfter > 0 && n == clearAfter {
			r.setState(p, "idle", 0)
			r.be.SetScreen(p, screen(t, "claude_ready.vt"))
		}
	}
	dlg := &app.Dialogs{
		Backend: r.be, Adapters: r.reg, Clock: r.clk, Marks: r.marks, Poll: r.cfg.Timing.Poll.Std(), Timeout: r.cfg.Timing.StartTimeout.Std(),
		Lock: func(context.Context, string) (func(), error) { return func() {}, nil },
	}
	if started {
		if err := dlg.Register(bg, p1); err != nil {
			t.Fatal(err)
		}
	}
	o := r.opts()
	o.Dialogs = dlg.OnPane
	r.w = watcher.New(o)
	return r
}

func TestWatcherAcceptsATrustDialogItSeesLater(t *testing.T) {
	r := dialogRig(t, config.TrustAccept)
	r.start()
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	eventually(t, "the trust keys are pressed", func() bool {
		r.clk.Advance(r.cfg.Timing.Poll.Std())
		return len(pressed(r, p1)) >= 2
	})
	quiet()
	if got := pressed(r, p1); !reflect.DeepEqual(got, []string{"down", "enter"}) {
		t.Fatalf("keys %v", got)
	}
	if got := pressed(r, p2); len(got) != 0 {
		t.Fatalf("another pane got keys: %v", got)
	}
}

func TestWatcherLeavesTrustDialogsAloneWithoutThePolicy(t *testing.T) {
	r := dialogRig(t, "")
	r.start()
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	for range 5 {
		r.clk.Advance(time.Second)
		quiet()
	}
	if got := pressed(r, p1); len(got) != 0 {
		t.Fatalf("no policy, but keys %v", got)
	}
}

func TestWatcherLeavesAPaneItDidNotStartAlone(t *testing.T) {
	r := dialogRigWith(t, config.TrustAccept, false, 2)
	r.start()
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	for range 5 {
		r.clk.Advance(time.Second)
		quiet()
	}
	if got := pressed(r, p1); len(got) != 0 {
		t.Fatalf("a pane rex-agents did not start got keys: %v", got)
	}
}

func TestWatcherKeysADialogThatDoesNotClearOnlyOnce(t *testing.T) {
	r := dialogRigWith(t, config.TrustAccept, true, 0)
	r.start()
	for range 4 {
		r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
		for range 6 {
			r.clk.Advance(r.cfg.Timing.StartTimeout.Std())
			quiet()
		}
	}
	if got := pressed(r, p1); !reflect.DeepEqual(got, []string{"down", "enter"}) {
		t.Fatalf("keys %v: a dialog that survived its keys must not be keyed again", got)
	}
}

func TestWatcherNeverAnswersAPermissionPrompt(t *testing.T) {
	for name, screenFile := range map[string]string{"permission": "claude_permission.vt", "second permission": "claude_permission2.vt"} {
		for _, mutated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s mutated=%v", name, mutated), func(t *testing.T) {
				r := dialogRig(t, config.TrustAccept)
				r.be.SetStatus(p1, &backend.StatusRecord{App: "claude-code", State: "blocked", Kind: "permission", Msg: "approve Bash: touch recorded-2", OwnerPID: 100})
				scr := dialogScreen(t, screenFile)
				if mutated {
					// The words of the trust dialog sit in the conversation above the prompt.
					var line backend.Line
					for _, c := range "I trust this folder" {
						line = append(line, backend.Cell{Rune: c})
					}
					scr = backend.Screen{Lines: append([]backend.Line{line}, scr.Lines...)}
				}
				r.be.SetScreen(p1, scr)
				neverAnswered(t, r)
			})
		}
	}
}

func neverAnswered(t *testing.T, r *rig) {
	t.Helper()
	r.start()
	r.be.emit(backend.Event{Kind: backend.StatusChanged, Pane: p1})
	for range 5 {
		r.clk.Advance(time.Second)
		quiet()
	}
	if got := pressed(r, p1); len(got) != 0 {
		t.Fatalf("a permission prompt got keys: %v", got)
	}
}
