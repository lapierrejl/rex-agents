package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent/fake"
)

func dir(cfg config.Config, hosts remote.Hosts) remote.Directory {
	return remote.Directory{Config: cfg, Hosts: hosts, Routes: &remote.MemoryRoutes{}}
}

var mac = remote.Dest{Name: "mac", Server: "mac.example.ts.net"}

func TestLendsSSHAgentFollowsTheFlagThenTheList(t *testing.T) {
	for _, tc := range []struct {
		listed bool
		flag   app.LendFlag
		want   bool
	}{
		{true, app.LendUnset, true},
		{false, app.LendUnset, false},
		{false, app.LendOn, true},
		{true, app.LendOff, false},
	} {
		got := app.LendsSSHAgent(func() bool { return tc.listed }, tc.flag)
		if got != tc.want {
			t.Errorf("%+v: %t", tc, got)
		}
	}
}

func TestLendStartsAForwardOnlyWhenNoneIsUp(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		k     fake.Keeper
		want  app.LendOutcome
		err   error
		asked []string
	}{
		{"none up", fake.Keeper{Where: "tab-1"}, app.Lending, nil, []string{"up mac.example.ts.net S", "start mac block:new"}},
		{"one up", fake.Keeper{IsUp: true}, app.AlreadyLent, nil, []string{"up mac.example.ts.net S"}},
		{"up unknown", fake.Keeper{UpErr: boom}, app.NotLent, boom, []string{"up mac.example.ts.net S"}},
		{"start fails", fake.Keeper{StartErr: boom}, app.NotLent, boom, []string{"up mac.example.ts.net S", "start mac block:new"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := tc.k
			got := app.Lender{Keeper: &k, Program: "/bin/rex-agents"}.Lend(context.Background(), mac, "S", "block:new")
			cmd := []string{"/bin/rex-agents", "forward-ssh-agent", "--host", "mac", "-w", "block:new"}
			if got.Outcome != tc.want || got.Err != tc.err || !slices.Equal(got.Command, cmd) || !slices.Equal(k.Asked, tc.asked) {
				t.Fatalf("%+v, asked %q", got, k.Asked)
			}
			if tc.want == app.Lending && got.Where != "tab-1" {
				t.Fatalf("where %q", got.Where)
			}
		})
	}
}

const readyJSON = `{"outcome":"ready","pane":"block:new","session":"S","name":"CE-1","harness":"claude","tab":"agents","argv":["claude"]}`

func TestLendingStartAsksForJSONAndLendsOnlyAfterASuccessfulStart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply remote.Reply
		start bool
		lent  bool
	}{
		{"ready", remote.Reply{Stdout: readyJSON}, true, true},
		{"not ready", remote.Reply{Exit: 1, Stdout: strings.Replace(readyJSON, "ready", "trust_prompt", 1)}, true, false},
		{"not a start result", remote.Reply{Exit: 1, Stderr: "rex-agents: unknown harness\n"}, false, false},
		{"exit 0, not a start result", remote.Reply{Stdout: "{}\n"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &remote.Fake{Answer: func(remote.Call) (remote.Reply, error) { return tc.reply, nil }}
			k := &fake.Keeper{}
			var set map[string]string
			argv := func(s map[string]string) []string { set = s; return []string{"start-agent"} }
			got, err := app.LendingStart{Peer: p, Lender: app.Lender{Keeper: k}}.Start(context.Background(), mac, remote.Origin{}, argv)
			if err != nil || got.Reply != tc.reply || (got.Start != nil) != tc.start || (got.Lent != nil) != tc.lent || set["json"] != "true" {
				t.Fatalf("%+v, %v, set %v", got, err, set)
			}
			if tc.lent && (got.Start.Pane != "block:new" || !slices.Equal(k.Asked, []string{"up mac.example.ts.net S", "start mac block:new"})) {
				t.Fatalf("start %+v, asked %q", got.Start, k.Asked)
			}
		})
	}
}

func TestSSHAgentForwardPicksTheSessionAndPassesTheExitOn(t *testing.T) {
	cfg := config.Defaults()
	cfg.Host.Name = "linux"
	cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
	a := &remote.FakeSSHAgent{SessionID: "session:s1", Exit: 130}
	var told string
	code, err := app.SSHAgentForward{Directory: dir(cfg, &remote.Fake{}), Agent: a}.Run(context.Background(),
		app.ForwardRequest{Host: "MAC", Pane: "worker", Agent: "/a.sock"}, func(h, s string) { told = h + " " + s })
	want := []string{`session mac.example.ts.net "worker"`, `forward mac.example.ts.net session:s1 "/a.sock"`}
	if err != nil || code != 130 || told != "mac session:s1" || !slices.Equal(a.Asked, want) {
		t.Fatalf("exit %d, %v, told %q, asked %q", code, err, told, a.Asked)
	}
}

func TestSSHAgentForwardRefusals(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		host, self string
		labelsErr  error
		sessionErr error
		want       error
		msg        string
	}{
		{"LOCAL", "linux", nil, nil, remote.ErrReservedHost, ""},
		{"Linux", "linux", nil, nil, remote.ErrThisMachine, ""},
		{"", "linux", nil, nil, remote.ErrThisMachine, ""},
		{"pc", "linux", nil, nil, remote.ErrUnknownHost, ""},
		{"pc", "linux", boom, nil, boom, ""},
		{"mac", "linux", nil, boom, boom, "mac: boom"},
	} {
		t.Run(tc.host+"/"+tc.self, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.Host.Name = tc.self
			cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
			a := &remote.FakeSSHAgent{SessionErr: tc.sessionErr}
			_, err := app.SSHAgentForward{Directory: dir(cfg, &remote.Fake{LabelsErr: tc.labelsErr}), Agent: a}.Run(context.Background(),
				app.ForwardRequest{Host: tc.host}, func(string, string) { t.Fatal("told of a session") })
			if !errors.Is(err, tc.want) || tc.msg != "" && err.Error() != tc.msg {
				t.Fatalf("%v, want %v", err, tc.want)
			}
		})
	}
}

func TestSSHAgentForwardAfterTheMachinesIDChanged(t *testing.T) {
	for _, tc := range []struct {
		name, host string
		forwarded  bool
	}{
		{"a typed name follows the machine it means now", "mac", true},
		{"its old id fails as changed", "h-old", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.Host.Name = "linux"
			cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
			hosts := &remote.Fake{IDs: map[string]backend.ServerID{"": {Host: "me", Instance: "i0"}, "mac.example.ts.net": {Host: "h-old", Instance: "i1"}}}
			d := dir(cfg, hosts)
			entries, _ := d.Entries(context.Background())
			d.Meet(context.Background(), entries, remote.ListedAs(entries))
			hosts.IDs["mac.example.ts.net"] = backend.ServerID{Host: "h-new", Instance: "i2"}
			a := &remote.FakeSSHAgent{SessionID: "session:s1", HostID: "h-new"}
			_, err := app.SSHAgentForward{Directory: d, Agent: a}.Run(context.Background(),
				app.ForwardRequest{Host: tc.host, Agent: "/a.sock"}, func(string, string) {})
			var changed *remote.ChangedError
			forwarded := slices.Contains(a.Asked, `forward mac.example.ts.net session:s1 "/a.sock"`)
			if forwarded != tc.forwarded || tc.forwarded && err != nil || !tc.forwarded && !errors.As(err, &changed) {
				t.Fatalf("%v, asked %q", err, a.Asked)
			}
		})
	}
}
