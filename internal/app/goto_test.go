package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// silentApp is an app that never answers.
type silentApp struct{ *fake.Fake }

func (silentApp) Show(ctx context.Context, _ backend.PaneRef, _ string, _ time.Duration) error {
	<-ctx.Done()
	return errors.New("signal: killed")
}

type timedApp struct {
	*fake.Fake
	wait time.Duration
}

func (a *timedApp) Show(_ context.Context, _ backend.PaneRef, _ string, wait time.Duration) error {
	a.wait = wait
	return nil
}

func TestTheAppGetsHalfOfTheTimeLimit(t *testing.T) {
	app := &timedApp{Fake: withAgent("block:a", "idle")}
	ref := backend.PaneRef{Host: "local", Session: "s", Pane: "block:a"}
	if err := (GoTo{Timeout: 8 * time.Second}).show(context.Background(), Located{Route: PaneHere, Backend: app, Ref: ref}); err != nil {
		t.Fatal(err)
	}
	if app.wait != 4*time.Second {
		t.Fatalf("the app was given %v, want 4s", app.wait)
	}
}

func TestGoToPane(t *testing.T) {
	ref := backend.PaneRef{Host: "local", Session: "s", Pane: "block:a"}
	for _, tc := range []struct {
		name    string
		showErr error
		silent  bool
		action  bool
		front   string
		selects *Selection
		pane    backend.PaneRef
		want    string
		focused []backend.PaneRef
		shown   []string
	}{
		{name: "shown", pane: ref, focused: []backend.PaneRef{ref}, shown: []string{"s window:w"}},
		{name: "in front: selected by the caller, the app is not asked", pane: ref, action: true, front: "i-work", showErr: errors.New("Remote Control is off"),
			focused: []backend.PaneRef{ref}, selects: &Selection{Session: "s", Tab: "window:w"}},
		{name: "another server in front: the app is asked", pane: ref, action: true, front: "i-other", showErr: errors.New("Remote Control is off"), focused: []backend.PaneRef{ref},
			want: `could not go to the agent: Remote Control is off. It is on mac-one, in session "work", tab "agents".`},
		{name: "this machine in front is not the other machine", pane: ref, action: true, showErr: errors.New("Remote Control is off"), focused: []backend.PaneRef{ref},
			want: `could not go to the agent: Remote Control is off. It is on mac-one, in session "work", tab "agents".`},
		{name: "refused", pane: ref, showErr: errors.New("Remote Control is off"), focused: []backend.PaneRef{ref},
			want: `could not go to the agent: Remote Control is off. It is on mac-one, in session "work", tab "agents".`},
		{name: "no answer in time", pane: ref, silent: true, focused: []backend.PaneRef{ref},
			want: `could not go to the agent: no answer within 30ms. It is on mac-one, in session "work", tab "agents".`},
		{name: "the pane is gone", pane: backend.PaneRef{Host: "local", Session: "s", Pane: "block:gone"},
			want: `could not go to the agent on mac-one: no such pane: "block:gone"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := withAgent("block:a", "idle")
			f.SetShowError(tc.showErr)
			f.SetServer(backend.ServerID{Host: "h-work", Instance: "i-work"})
			var be backend.Backend = f
			if tc.silent {
				be = silentApp{f}
			}
			g := GoTo{Timeout: 30 * time.Millisecond}
			loc := Located{Route: PaneServer, To: remote.Dest{Name: "mac-one"}, Backend: be, Ref: tc.pane}
			var selects *Selection
			var err error
			if tc.action {
				selects, err = g.selectOrShow(context.Background(), loc, tc.front)
			} else {
				err = g.show(context.Background(), loc)
			}
			if !reflect.DeepEqual(selects, tc.selects) {
				t.Errorf("selects %v, want %v", selects, tc.selects)
			}
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
			if !reflect.DeepEqual(f.Focused(), tc.focused) || !reflect.DeepEqual(f.Shown(), tc.shown) {
				t.Errorf("focused %v, shown %v", f.Focused(), f.Shown())
			}
		})
	}
}
