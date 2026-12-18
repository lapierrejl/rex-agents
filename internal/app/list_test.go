package app

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

func withAgent(id, state string) *fake.Fake {
	f := fake.New()
	ref := backend.PaneRef{Host: "local", Session: "s", Pane: id}
	f.AddPane(ref, "worker", 1)
	f.SetStatus(ref, &backend.StatusRecord{App: "claude-code", State: state})
	f.SetPlace(ref, "work", "window:w", "agents", "/w/repo")
	return f
}

type servers map[string]backend.Backend

func (s servers) Server(server string) backend.Backend { return s[server] }

func directory(cfg config.Config) remote.Directory {
	return remote.Directory{Config: cfg, Hosts: &remote.Fake{}, Routes: &remote.MemoryRoutes{}}
}

type down struct{ *fake.Fake }

func (down) Snapshot(context.Context, string) (backend.Snapshot, error) {
	return backend.Snapshot{}, errors.New("connection refused")
}

func TestListRowSaysWhereTheAgentIsAndThatItWaits(t *testing.T) {
	cfg := config.Defaults()
	rows, err := Lister{Backend: withAgent("block:a", "blocked"), Adapters: registry(t), Rules: cfg.Rules(), Counts: Uncounted{}}.List(context.Background(), Agents)
	if err != nil {
		t.Fatal(err)
	}
	want := []AgentRow{{
		Pane: "block:a", Session: "s", Label: "worker", Name: "worker", Tab: "agents", Harness: "claude", State: "blocked",
		Cwd: "/w/repo", SessionLabel: "work", TabID: "window:w", Waiting: true, Target: "block:a",
	}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("%+v", rows)
	}
}

func TestListAgentWhoseRecordOwnerIsGoneIsUnknown(t *testing.T) {
	f := withAgent("block:a", "idle")
	f.SetStatus(backend.PaneRef{Host: "local", Session: "s", Pane: "block:a"}, &backend.StatusRecord{App: "claude-code", State: "idle", OwnerPID: 99})
	rows, err := Lister{Backend: f, Adapters: registry(t), Counts: Uncounted{}}.List(context.Background(), Agents)
	if err != nil || len(rows) != 1 || rows[0].State != "unknown" {
		t.Fatalf("%+v, %v", rows, err)
	}
}

func TestListEverywhere(t *testing.T) {
	far := servers{
		"unix:///up":   withAgent("block:b", "idle"),
		"unix:///down": down{fake.New()},
		"unix:///self": withAgent("block:a", "idle"),
	}
	cfg := config.Defaults()
	cfg.Hosts = map[string]config.Host{
		"up": {Server: "unix:///up"}, "down": {Server: "unix:///down"}, "alias": {Server: "unix:///self"},
	}
	for _, tc := range []struct {
		name        string
		hostName    string
		rows        []string
		unreachable []Unreachable
	}{
		{"one machine fails, the rest list, a pane seen here keeps its row", "here", []string{"block:a@", "block:b@up"}, []Unreachable{{Host: "down", Error: "connection refused"}}},
		{"no host.name lists the others all the same", "", []string{"block:a@", "block:b@up"}, []Unreachable{{Host: "down", Error: "connection refused"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := cfg
			c.Host.Name = tc.hostName
			rows, unreachable, err := Everywhere{c, directory(c), far, Lister{Backend: withAgent("block:a", "idle"), Adapters: registry(t), Counts: Uncounted{}}}.List(context.Background(), Agents)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range rows {
				got = append(got, r.Pane+"@"+r.Host)
			}
			if !reflect.DeepEqual(got, tc.rows) || !reflect.DeepEqual(unreachable, tc.unreachable) {
				t.Fatalf("%q %+v", got, unreachable)
			}
		})
	}
}

// silent answers only when its caller gives up.
type silent struct{ *fake.Fake }

func (silent) Snapshot(ctx context.Context, _ string) (backend.Snapshot, error) {
	<-ctx.Done()
	return backend.Snapshot{}, errors.New("signal: killed")
}

func TestListEverywhereGivesUpOnAMachineAfterTheListTimeout(t *testing.T) {
	cfg := config.Defaults()
	cfg.Host.Name = "here"
	cfg.Remote.ListTimeout = config.Duration(20e6)
	cfg.Hosts = map[string]config.Host{"asleep": {Server: "unix:///asleep"}}
	_, unreachable, err := Everywhere{cfg, directory(cfg), servers{"unix:///asleep": silent{fake.New()}}, Lister{Backend: fake.New(), Adapters: registry(t), Counts: Uncounted{}}}.List(context.Background(), Agents)
	if err != nil || !reflect.DeepEqual(unreachable, []Unreachable{{Host: "asleep", Error: "no answer within 20ms"}}) {
		t.Fatalf("%+v, %v", unreachable, err)
	}
}

// namedPane adds an agent pane to f in session s and tab "agents".
func namedPane(f *fake.Fake, session, id, label, title, msg string) {
	ref := backend.PaneRef{Host: "local", Session: session, Pane: id}
	f.AddPane(ref, label, 1)
	f.SetStatus(ref, &backend.StatusRecord{App: "claude-code", State: "idle", Msg: msg})
	f.SetPlace(ref, session, "window:w", "agents", "/w/repo")
	f.SetForeground(ref, 1, "claude")
	f.SetTitle(ref, title)
}

func TestListNamesAgentsSoTheyCanBeToldApart(t *testing.T) {
	f := fake.New()
	namedPane(f, "s", "block:1", "rex-agents", "✳ whatever", "Opened PR #31")
	namedPane(f, "s", "block:2", "rex-agents", "", "Done")
	namedPane(f, "s", "block:3", "shell", "⠂ Fix the build", "")
	namedPane(f, "s", "block:4", "shell", "Claude Code", "")
	namedPane(f, "other", "block:5", "rex-agents", "", "")
	rows, err := Lister{Backend: f, Adapters: registry(t), Counts: Uncounted{}}.List(context.Background(), Agents)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, r := range rows {
		got[r.Pane] = [2]string{r.Name, r.Doing}
	}
	want := map[string][2]string{
		"block:1": {"rex-agents #1", "Opened PR #31"},
		"block:2": {"rex-agents #2", ""},
		"block:3": {"Fix the build", ""},
		"block:4": {"agents", ""},
		"block:5": {"rex-agents", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}

func TestListDoesNotNumberTwinsOnTwoMachines(t *testing.T) {
	here, there := fake.New(), fake.New()
	namedPane(here, "s", "block:a", "rex-agents", "", "")
	namedPane(there, "s", "block:b", "rex-agents", "", "")
	cfg := config.Defaults()
	cfg.Host.Name = "here"
	cfg.Hosts = map[string]config.Host{"mac": {Server: "unix:///mac"}}
	rows, _, err := Everywhere{cfg, directory(cfg), servers{"unix:///mac": there}, Lister{Backend: here, Adapters: registry(t), Counts: Uncounted{}}}.List(context.Background(), Agents)
	if err != nil || len(rows) != 2 || rows[0].Name != "rex-agents" || rows[1].Name != "rex-agents" {
		t.Fatalf("%+v, %v", rows, err)
	}
}

func TestAListingWithoutTheHostListLeavesALabelItsID(t *testing.T) {
	ctx := context.Background()
	mac := fake.New()
	mac.SetServer(backend.ServerID{Host: "h", Instance: "i1"})
	cfg := config.Defaults()
	cfg.Host.Name = "here"
	cfg.Hosts = map[string]config.Host{"mac": {Server: "unix:///mac"}}
	hosts := &remote.Fake{Listing: []remote.ListedHost{{Label: "m2", Endpoints: []string{"e"}}},
		IDs: map[string]backend.ServerID{"": {Host: "me", Instance: "i0"}, "unix:///mac": {Host: "h", Instance: "i1"}, "m2": {Host: "h", Instance: "i1"}}}
	dir := remote.Directory{Config: cfg, Hosts: hosts, Routes: &remote.MemoryRoutes{}}
	entries, _ := dir.Entries(ctx)
	dir.Meet(ctx, entries, remote.ListedAs(entries))
	hosts.LabelsErr = errors.New("rex is away")
	if _, _, err := (Everywhere{cfg, dir, servers{"unix:///mac": mac}, Lister{Backend: fake.New(), Adapters: registry(t), Counts: Uncounted{}}}).List(ctx, Agents); err != nil {
		t.Fatal(err)
	}
	hosts.LabelsErr = nil
	if m, _, err := dir.Machine(ctx, "m2"); err != nil || m.ID != "h" {
		t.Fatalf("a listing that read no labels took m2's id: %+v %v", m, err)
	}
}
