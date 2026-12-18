package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// doctorDir is the machine here, which knows mac from [hosts] and the
// labels from rex.
func doctorDir(peer *remote.Fake) remote.Directory {
	cfg := config.Defaults()
	cfg.Host.Name = "here"
	cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
	return remote.Directory{Config: cfg, Hosts: peer, Routes: &remote.MemoryRoutes{}}
}

// machines is a MachinesCheck on the machine here.
func machines(peer *remote.Fake) app.MachinesCheck {
	return app.MachinesCheck{Directory: doctorDir(peer), Client: remote.Client{Peer: peer, Timeout: 20 * time.Second}}
}

func TestMachinesCheckGivesEachOutcomeItsResult(t *testing.T) {
	const wake = "run rex hosts check mac; wake it or bring it back on the network"
	for _, tc := range []struct {
		name   string
		reply  remote.Reply
		err    error
		status app.CheckStatus
		detail string
		fix    string
	}{
		{"reached", remote.Reply{Stdout: "no agents\n"}, nil,
			app.CheckOK, "reached; it knows this machine", ""},
		{"not reachable", remote.Reply{}, &remote.UnreachableError{Err: &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "dial: no route"}},
			app.CheckWarn, "not reachable: no reply from mac: rex exited 1: dial: no route", wake},
		{"no reply in time", remote.Reply{}, remote.ErrUnknownOutcome,
			app.CheckWarn, "no reply within 20s, or the reply was lost", wake},
		{"no rex-agents there", remote.Reply{}, remote.ErrNoProgram,
			app.CheckWarn, "rex-agents not found on mac",
			"put rex-agents on mac's login PATH, or set hosts.mac.program to its absolute path (guide section 4, step 4)"},
		{"too old", remote.Reply{}, &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "unknown command"},
			app.CheckWarn, "no reply from mac: rex exited 1: unknown command; its rex-agents may be too old",
			"upgrade rex-agents on mac (guide section 8)"},
		{"it does not know this machine",
			remote.Reply{Exit: 1, Stderr: "rex-agents: receive: \"here\" is not a host in [hosts] or in rex hosts list, so a reply could not reach it\n"}, nil,
			app.CheckWarn, "mac does not know this machine", "on mac, run rex hosts add LABEL ENDPOINT for this machine, under any label (guide section 4, step 5)"},
		{"it could not read this machine's id",
			remote.Reply{Exit: 1, Stderr: "rex-agents: receive: \"\" is not a host in [hosts] or in rex hosts list, so a reply could not reach it: no listed machine has answered here with its host id\n"}, nil,
			app.CheckWarn, "mac could not read this machine's host id", "on mac, run rex hosts check with its label for this machine"},
		{"0.6.0 there and no host.name here", remote.Reply{}, &remote.NeedsNameError{Host: "mac"},
			app.CheckWarn, "mac runs rex-agents 0.6.0 or older, which knows this machine only by its host.name",
			"set host.name here to the label mac has for this machine, or upgrade rex-agents on mac (guide section 8)"},
		{"another refusal", remote.Reply{Exit: 1, Stderr: "rex-agents: the state directory is not writable\n"}, nil,
			app.CheckWarn, "rex-agents: the state directory is not writable", ""},
		{"another error", remote.Reply{}, errors.New("rex: broken pipe"),
			app.CheckWarn, "rex: broken pipe", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := &remote.Fake{Answer: func(remote.Call) (remote.Reply, error) { return tc.reply, tc.err }}
			got := machines(peer).Run(context.Background())
			want := app.CheckResult{Name: "machine mac", Status: tc.status, Detail: tc.detail, Fix: tc.fix, Connection: true}
			if len(got) != 1 || got[0] != want {
				t.Fatalf("got %+v\nwant %+v", got, want)
			}
		})
	}
}

func TestMachinesCheckSendsOnlyListAgentsFromThisMachineInNameOrder(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"Studio"}}
	got := machines(peer).Run(context.Background())
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	if want := []string{"machine Studio", "machine mac"}; !slices.Equal(names, want) {
		t.Fatalf("results = %q, want %q", names, want)
	}
	var to []string
	for _, c := range peer.Calls() {
		to = append(to, c.To.Server)
		if !slices.Equal(c.Argv, []string{"list-agents"}) || c.From != (remote.Origin{Host: "here"}) {
			t.Errorf("call = %+v", c)
		}
	}
	slices.Sort(to)
	if want := []string{"Studio", "mac.example.ts.net"}; !slices.Equal(to, want) {
		t.Fatalf("called %q, want %q", to, want)
	}
}

func TestMachinesCheckStillChecksHostsWhenTheLabelsCannotBeRead(t *testing.T) {
	peer := &remote.Fake{LabelsErr: errors.New("rex is down")}
	got := machines(peer).Run(context.Background())
	if len(got) != 1 || got[0].Name != "machine mac" || got[0].Status != app.CheckOK {
		t.Fatalf("got %+v", got)
	}
}

func TestMachinesCheckWithNoHostNameCallsEachMachineWithoutOne(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"Studio"}}
	c := machines(peer)
	c.Directory.Config.Host.Name = ""
	if got := c.Run(context.Background()); len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for _, call := range peer.Calls() {
		if call.From.Host != "" {
			t.Fatalf("call from %+v", call.From)
		}
	}
}

func TestMachinesCheckGivesOneResultPerMachine(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"m", "mac-mini", "here-too"}, IDs: map[string]backend.ServerID{
		"": {Host: "h-here", Instance: "i0"}, "here-too": {Host: "h-here", Instance: "i0"},
		"mac.example.ts.net": {Host: "h-mac", Instance: "i1"}, "m": {Host: "h-mac", Instance: "i1"}, "mac-mini": {Host: "h-mac", Instance: "i1"},
	}}
	got := machines(peer).Run(context.Background())
	if len(got) != 1 || got[0].Name != "machine mac" || got[0].Status != app.CheckOK {
		t.Fatalf("got %+v", got)
	}
	if calls := peer.Calls(); len(calls) != 1 || calls[0].To.ID != "h-mac" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestClonesCheckWarnsOfAnIDTwoMachinesShare(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"b", "c"}, IDs: map[string]backend.ServerID{
		"": {Host: "h-here", Instance: "i0"}, "mac.example.ts.net": {Host: "h-mac", Instance: "i1"},
		"b": {Host: "h-b", Instance: "i2"}, "c": {Host: "h-b", Instance: "i3"},
	}}
	got := app.ClonesCheck{Directory: doctorDir(peer)}.Run(context.Background())
	var names []string
	for _, r := range got {
		if r.Status != app.CheckWarn || !strings.Contains(r.Fix, "delete host-id") {
			t.Fatalf("%+v", r)
		}
		names = append(names, r.Name)
	}
	if slices.Sort(names); !slices.Equal(names, []string{"clone b", "clone c"}) {
		t.Fatalf("got %q", names)
	}
}

func TestLabelsCheckWarnsOfALabelSpelledAsANameForAnotherMachine(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"HERE", "Mac", "b"}, IDs: map[string]backend.ServerID{
		"": {Host: "h-here", Instance: "i0"}, "HERE": {Host: "h-b", Instance: "i2"},
		"mac.example.ts.net": {Host: "h-mac", Instance: "i1"}, "Mac": {Host: "h-c", Instance: "i3"}, "b": {Host: "h-b", Instance: "i2"},
	}}
	got := app.LabelsCheck{Directory: doctorDir(peer)}.Run(context.Background())
	want := []app.CheckResult{
		{Name: "label HERE", Status: app.CheckWarn, Detail: "the label HERE reaches another machine than HERE means here, so that machine is shown by its id", Fix: "rename the label, in the Rex app where one runs"},
		{Name: "label Mac", Status: app.CheckWarn, Detail: "the label Mac reaches another machine than Mac means here, so that machine is shown by its id", Fix: "rename the label, in the Rex app where one runs"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	peer.IDs["HERE"], peer.IDs["Mac"] = peer.IDs[""], peer.IDs["mac.example.ts.net"]
	if got := (app.LabelsCheck{Directory: doctorDir(peer)}).Run(context.Background()); len(got) != 0 {
		t.Fatalf("labels that reach the machine their name means: %+v", got)
	}
}

// Each answer waits for the other call to arrive, which only calls made at
// once satisfy within the second.
func TestMachinesCheckCallsTheMachinesAtOnce(t *testing.T) {
	both := make(chan struct{})
	var mu sync.Mutex
	arrived := 0
	peer := &remote.Fake{HostLabels: []string{"Studio"}, Answer: func(remote.Call) (remote.Reply, error) {
		mu.Lock()
		if arrived++; arrived == 2 {
			close(both)
		}
		mu.Unlock()
		select {
		case <-both:
			return remote.Reply{}, nil
		case <-time.After(time.Second):
			return remote.Reply{}, remote.ErrUnknownOutcome
		}
	}}
	for _, r := range machines(peer).Run(context.Background()) {
		if r.Status != app.CheckOK {
			t.Errorf("%+v", r)
		}
	}
}
