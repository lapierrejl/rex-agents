package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// replacing shows another prompt from its second snapshot on.
type replacing struct {
	*fake.Fake
	second backend.Screen
	reads  int
}

func (r *replacing) Snapshot(ctx context.Context, id string) (backend.Snapshot, error) {
	snap, err := r.Fake.Snapshot(ctx, id)
	if r.reads++; r.reads > 1 && err == nil {
		snap.Panes[0].Screen = r.second
	}
	return snap, err
}

func TestRespondFromSnapshots(t *testing.T) {
	cfg := config.Defaults()
	reg := registry(t)
	asking, rec := dialog(t, "claude_permission")
	other, _ := dialog(t, "claude_permission2")
	ad, _ := reg.ByName("claude")
	p, _ := ad.Prompt(rec, asking)
	for _, tc := range []struct {
		name   string
		second backend.Screen
		keys   int
		want   RefusalKind
	}{
		{"the same prompt both times", asking, 1, 0},
		{"another prompt before the first key", other, 0, PromptChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fake.New()
			f.AddPane(pane, "worker", 1)
			f.SetStatus(pane, rec)
			f.SetScreen(pane, asking)
			be := &replacing{Fake: f, second: tc.second}
			r := Responder{Backend: be, Adapters: reg, Rules: cfg.Rules(), Reader: SnapshotReader{be, reg}, Dialogs: unlocked()}
			_, _, err := r.Respond(context.Background(), pane, p.ID, 1)
			var refusal *Refusal
			if tc.want == 0 && err != nil || tc.want != 0 && (!errors.As(err, &refusal) || refusal.Kind != tc.want) {
				t.Fatalf("%v", err)
			}
			if keys := f.SentKeys(); len(keys) != tc.keys {
				t.Fatalf("pressed %v", keys)
			}
		})
	}
}

func TestRespondFromSnapshotsReadsNothingWithoutTheDialogLock(t *testing.T) {
	f := fake.New()
	f.AddPane(pane, "worker", 1)
	held := errors.New("held")
	be := &replacing{Fake: f}
	var locked string
	r := Responder{Backend: be, Adapters: registry(t), Reader: SnapshotReader{be, registry(t)}, Dialogs: &Dialogs{
		Lock: func(_ context.Context, name string) (func(), error) { locked = name; return nil, held },
		Poll: time.Second,
	}}
	_, _, err := r.Respond(context.Background(), pane, "id", 1)
	if !errors.Is(err, held) || locked != "dialog-"+pane.Pane || be.reads != 0 {
		t.Fatalf("err %v, lock %q, %d reads", err, locked, be.reads)
	}
}

func TestResolveOnMatchesALabelOverTheAgents(t *testing.T) {
	f := withAgent("block:a", "idle")
	ref, _, err := resolveOn(context.Background(), f, "worker")
	if err != nil || ref.Pane != "block:a" {
		t.Fatalf("%+v, %v", ref, err)
	}
	if _, _, err := resolveOn(context.Background(), f, "block:gone"); !errors.Is(err, backend.ErrNoPane) {
		t.Fatalf("%v", err)
	}
}

type oneServer struct {
	be    backend.Backend
	asked []string
}

func (s *oneServer) Server(server string) backend.Backend {
	s.asked = append(s.asked, server)
	return s.be
}

func TestLocate(t *testing.T) {
	f := fake.New()
	f.AddPane(pane, "worker", 1)
	f.SetStatus(pane, &backend.StatusRecord{})
	cfg := config.Defaults()
	cfg.Host.Name = "linux"
	cfg.Hosts = map[string]config.Host{"mac": {Name: "mac", Server: "mac-srv", Program: []string{"rex-agents"}}}
	for _, tc := range []struct {
		name   string
		window string
		server bool
		route  PaneRoute
		err    string
		asked  int
	}{
		{"a pane here, not looked for", "worker", false, PaneHere, "", 0},
		{"forwarded", "worker@mac", false, PaneForward, "", 0},
		{"forwarded, no pane given", "@mac", false, 0, "-w @mac names no pane: give PANE@mac", 0},
		{"read through its server", "worker@mac", true, PaneServer, "", 1},
		{"read through its server, no such pane", "nope@mac", true, 0, `mac: no such pane: "nope"`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &oneServer{be: f}
			loc := Locator{Servers: s, Destination: Destination{Config: cfg, Directory: directory(cfg)}, Local: f}
			locate := loc.Locate
			if tc.server {
				locate = loc.ThroughRex
			}
			l, err := locate(context.Background(), tc.window)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("err %v, want %q", err, tc.err)
				}
			} else if err != nil || l.Route != tc.route {
				t.Fatalf("%+v %v", l, err)
			}
			if len(s.asked) != tc.asked {
				t.Fatalf("servers asked %v", s.asked)
			}
			if tc.route == PaneServer && (l.Ref.Pane != pane.Pane || s.asked[0] != "mac-srv") {
				t.Fatalf("%+v asked %v", l, s.asked)
			}
		})
	}
}

func TestFindResolvesAPaneHereAndNamesAMachineThatIsNotOne(t *testing.T) {
	f := fake.New()
	f.AddPane(pane, "worker", 1)
	cfg := config.Defaults()
	loc := Locator{Destination: Destination{Config: cfg, Directory: directory(cfg)}, Local: f}
	got, err := loc.Find(context.Background(), Located{Query: "worker"})
	if err != nil || got.Ref.Pane != pane.Pane || got.Backend == nil || got.Reader == nil {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = loc.Find(context.Background(), Located{Query: "nope@nowhere", Target: core.Target{Query: "nope@nowhere", Unknown: "nowhere"}})
	if err == nil || !strings.HasSuffix(err.Error(), "(nowhere is not a known machine: not in [hosts] or in rex hosts list)") {
		t.Fatalf("%v", err)
	}
}

func machineMoved(t *testing.T, cached string) (Locator, *fake.Fake) {
	t.Helper()
	f := fake.New()
	f.AddPane(pane, "worker", 1)
	f.SetStatus(pane, &backend.StatusRecord{})
	f.SetServer(backend.ServerID{Host: "h-new", Instance: "i-new"})
	cfg := config.Defaults()
	cfg.Hosts = map[string]config.Host{"mac": {Name: "mac", Server: "mac-srv", Program: []string{"rex-agents"}}}
	routes := &remote.MemoryRoutes{}
	_ = routes.Save(context.Background(), []remote.CachedMachine{{ID: cached, Routes: []remote.CachedRoute{{Route: "mac-srv"}}}})
	hosts := &remote.Fake{IDs: map[string]backend.ServerID{"": {Host: "me", Instance: "i0"}, "mac-srv": {Host: "h-new", Instance: "i-new"}}}
	dir := remote.Directory{Config: cfg, Hosts: hosts, Routes: routes}
	return Locator{Servers: &oneServer{be: f}, Destination: Destination{Config: cfg, Directory: dir}, Local: f}, f
}

func TestLocateByANameFollowsItToTheMachineItMeansNow(t *testing.T) {
	loc, _ := machineMoved(t, "h-old")
	l, err := loc.ThroughRex(context.Background(), "worker@mac")
	if err != nil || l.Route != PaneServer || l.To.ID != "h-new" {
		t.Fatalf("%+v %v", l, err)
	}
}

func TestLocateByAnIDThatMovedFailsAsAChangedMachine(t *testing.T) {
	loc, _ := machineMoved(t, "h-old")
	_, err := loc.ThroughRex(context.Background(), "worker@h-old")
	var changed *remote.ChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("%v", err)
	}
}

// byServer is a backend for each server, recording which were asked.
type byServer struct {
	be    map[string]backend.Backend
	asked []string
}

func (s *byServer) Server(server string) backend.Backend {
	s.asked = append(s.asked, server)
	return s.be[server]
}

func TestLocateThroughAMachineWithTwoRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, window string
		firstDown    bool
		err          error
		asked        []string
	}{
		{"the first route does not answer", "worker@mac", true, nil, []string{"mac-srv", "mac2"}},
		{"no such pane where the first route answers", "block:gone@mac", false, backend.ErrNoPane, []string{"mac-srv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fake.New()
			f.AddPane(pane, "worker", 1)
			f.SetStatus(pane, &backend.StatusRecord{})
			f.SetServer(backend.ServerID{Host: "h", Instance: "i1"})
			var first backend.Backend = f
			if tc.firstDown {
				first = down{f}
			}
			cfg := config.Defaults()
			cfg.Hosts = map[string]config.Host{"mac": {Name: "mac", Server: "mac-srv", Program: []string{"rex-agents"}}}
			hosts := &remote.Fake{Listing: []remote.ListedHost{{Label: "mac2", Endpoints: []string{"e"}}},
				IDs: map[string]backend.ServerID{"": {Host: "me", Instance: "i0"}, "mac-srv": {Host: "h", Instance: "i1"}, "mac2": {Host: "h", Instance: "i1"}}}
			dir := remote.Directory{Config: cfg, Hosts: hosts, Routes: &remote.MemoryRoutes{}}
			entries, _ := dir.Entries(context.Background())
			dir.Meet(context.Background(), entries, remote.ListedAs(entries))
			s := &byServer{be: map[string]backend.Backend{"mac-srv": first, "mac2": f}}
			l, err := Locator{Servers: s, Destination: Destination{Config: cfg, Directory: dir}, Local: f}.ThroughRex(context.Background(), tc.window)
			if tc.err == nil && (err != nil || l.Ref.Pane != pane.Pane) || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("%+v %v", l, err)
			}
			if !slices.Equal(s.asked, tc.asked) {
				t.Fatalf("asked %v", s.asked)
			}
		})
	}
}
