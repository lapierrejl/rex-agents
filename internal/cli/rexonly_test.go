package cli_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

type oneServer struct {
	be    backend.Backend
	asked []string
}

func (s *oneServer) Server(server string) backend.Backend {
	s.asked = append(s.asked, server)
	return s.be
}

func TestRexOnlyNeedsAPaneOnAnotherMachine(t *testing.T) {
	for _, tc := range []struct {
		name, window, hostName, want string
	}{
		{"no @HOST", "worker", "linux", "--rex-only needs PANE@HOST"},
		{"this machine's own name", "worker@linux", "linux", "--rex-only needs PANE@HOST"},
	} {
		for _, cmd := range [][]string{{"peek-prompt"}, {"respond", "1", "--prompt", "abc"}} {
			t.Run(tc.name+" "+cmd[0], func(t *testing.T) {
				r, p := newRemoteRig(t)
				s := &oneServer{}
				r.deps.Config.Host.Name, r.deps.Servers = tc.hostName, s
				res := r.run(append(cmd, "--rex-only", "-w", tc.window)...)
				if res.err == nil || !strings.Contains(res.err.Error(), tc.want) {
					t.Fatalf("err %v", res.err)
				}
				if len(s.asked) != 0 || len(p.Calls()) != 0 {
					t.Fatalf("reached %v, %d calls", s.asked, len(p.Calls()))
				}
			})
		}
	}
}

// snapshotOnly is a server whose panes can be read by Snapshot alone.
type snapshotOnly struct{ *keyed }

var errSeparateRead = errors.New("read without Snapshot")

func (snapshotOnly) Status(context.Context, backend.PaneRef) (*backend.StatusRecord, error) {
	return nil, errSeparateRead
}

func (snapshotOnly) Capture(context.Context, backend.PaneRef) (backend.Screen, error) {
	return backend.Screen{}, errSeparateRead
}

func (snapshotOnly) Foreground(context.Context, backend.PaneRef) (int, string, error) {
	return 0, "", errSeparateRead
}

func TestRespondRexOnlyReadsBySnapshotUnderThisMachinesDialogLock(t *testing.T) {
	r, k := permissionRig(t)
	id := decode(t, r.run("peek-prompt", "-w", "worker", "--json").out)["prompt"].(map[string]any)["id"].(string)
	here := fake.New()
	r.deps.Backend = here
	r.deps.Config.Host.Name = "linux"
	r.deps.Config.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
	r.deps.Peer = &remote.Fake{}
	s := &oneServer{be: snapshotOnly{k}}
	r.deps.Servers = s
	var locks []string
	var keysAtRelease []string
	r.deps.Dialogs = &app.Dialogs{Lock: func(_ context.Context, name string) (func(), error) {
		if len(keys(k.Fake)) != 0 {
			t.Error("a key was pressed before the lock was taken")
		}
		locks = append(locks, name)
		return func() { keysAtRelease = keys(k.Fake) }, nil
	}}
	res := r.run("respond", "--rex-only", "-w", "worker@mac", "4", "--prompt", id)
	if res.err != nil {
		t.Fatalf("%v\n%s", res.err, res.out)
	}
	if !reflect.DeepEqual(locks, []string{"dialog-block:aaaa1111"}) || !reflect.DeepEqual(keysAtRelease, []string{"4"}) {
		t.Fatalf("locks %v, keys at release %v", locks, keysAtRelease)
	}
	if !reflect.DeepEqual(s.asked, []string{"mac.example.ts.net"}) || len(here.SentKeys()) != 0 {
		t.Fatalf("asked %v, keys here %v", s.asked, here.SentKeys())
	}
}

func TestFocusPane(t *testing.T) {
	here := backend.PaneRef{Host: "local", Session: sess, Pane: "block:aaaa1111"}
	there := backend.PaneRef{Host: "local", Session: "session:far", Pane: "block:bbbb2222"}
	for _, tc := range []struct {
		window                string
		flags                 []string
		local, remote         []backend.PaneRef
		shownHere, shownThere []string
		out                   string
	}{
		{window: "worker", local: []backend.PaneRef{here}},
		{window: "worker@mac", remote: []backend.PaneRef{there}},
		{window: "worker", flags: []string{"--show"}, local: []backend.PaneRef{here}, shownHere: []string{sess + " window:here"}},
		{window: "worker@mac", flags: []string{"--show"}, remote: []backend.PaneRef{there}, shownThere: []string{"session:far window:there"}},
		{window: "worker", flags: []string{"--show", "--front="}, local: []backend.PaneRef{here}, shownHere: []string{sess + " window:here"}, out: "{}"},
		{window: "worker", flags: []string{"--show", "--front=i-mac"}, local: []backend.PaneRef{here}, shownHere: []string{sess + " window:here"}, out: "{}"},
		{window: "worker@mac", flags: []string{"--show", "--front=i-mac"}, remote: []backend.PaneRef{there},
			out: `{"select":{"session_id":"session:far","window_id":"window:there"}}`},
		{window: "worker@mac", flags: []string{"--show", "--front="}, remote: []backend.PaneRef{there}, shownThere: []string{"session:far window:there"}, out: "{}"},
		{window: "worker@mac", flags: []string{"--show", "--front=elsewhere"}, remote: []backend.PaneRef{there}, shownThere: []string{"session:far window:there"}, out: "{}"},
	} {
		t.Run(strings.Join(append([]string{tc.window}, tc.flags...), " "), func(t *testing.T) {
			r, _ := newRemoteRig(t)
			r.deps.Backend = r.be
			r.be.AddPane(backend.PaneRef{Host: "local", Session: sess, Pane: "block:other"}, "other", 1)
			r.be.AddPane(here, "worker", 1)
			r.be.SetPlace(here, "home", "window:here", "agents", "/w")
			far := fake.New()
			far.SetServer(backend.ServerID{Host: "h-mac", Instance: "i-mac"})
			far.AddPane(there, "worker", 1)
			far.SetPlace(there, "far", "window:there", "agents", "/w")
			r.deps.Config.Timing.ShowTimeout = config.Defaults().Timing.ShowTimeout
			far.SetStatus(there, rec("claude-code", "idle"))
			r.deps.Servers = &oneServer{be: far}
			res := r.run(append([]string{"focus-pane", "-w", tc.window}, tc.flags...)...)
			if res.err != nil {
				t.Fatalf("%v\n%s", res.err, res.out)
			}
			if !reflect.DeepEqual(r.be.Focused(), tc.local) || !reflect.DeepEqual(far.Focused(), tc.remote) {
				t.Fatalf("here %v, there %v", r.be.Focused(), far.Focused())
			}
			if tc.out != "" && strings.TrimSpace(res.out) != tc.out {
				t.Fatalf("printed %q, want %q", res.out, tc.out)
			}
			if !reflect.DeepEqual(r.be.Shown(), tc.shownHere) || !reflect.DeepEqual(far.Shown(), tc.shownThere) {
				t.Fatalf("shown here %v, there %v", r.be.Shown(), far.Shown())
			}
		})
	}
}
