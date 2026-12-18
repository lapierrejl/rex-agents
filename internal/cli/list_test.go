package cli_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

type serverMap map[string]backend.Backend

func (s serverMap) Server(server string) backend.Backend { return s[server] }

type refusing struct{ *fake.Fake }

func (refusing) Snapshot(context.Context, string) (backend.Snapshot, error) {
	return backend.Snapshot{}, errors.New("connection refused")
}

func listRig(t *testing.T) (*rig, *bytes.Buffer) {
	r := newRig(t)
	r.deps.Queue, r.deps.Mail = r.queue, r.mail
	ref := r.pane("aaaa1111", "worker", rec("claude-code", "working"), backend.Screen{})
	r.be.SetPlace(ref, "work", "window:w", "agents", "/w/repo")

	far := fake.New()
	there := backend.PaneRef{Host: "local", Session: "session:far", Pane: "block:bbbb2222"}
	far.AddPane(there, "reviewer-on-the-mac", 9)
	far.SetStatus(there, rec("claude-code", "idle"))
	far.SetPlace(there, "far", "window:f", "review", "/f/repo")

	r.deps.Config.Host.Name = "linux"
	r.deps.Config.Hosts = map[string]config.Host{"mac": {Server: "unix:///mac"}, "desk": {Server: "unix:///desk"}}
	r.deps.Peer = &remote.Fake{}
	r.deps.Servers = serverMap{"unix:///mac": far, "unix:///desk": refusing{fake.New()}}
	errw := &bytes.Buffer{}
	r.errw = errw
	var out bytes.Buffer
	r.w = &out
	return r, errw
}

func TestListAgentsOutput(t *testing.T) {
	for _, tc := range []struct {
		name           string
		args           []string
		stdout, stderr string
		refused        string
	}{
		{name: "this machine, as in 0.6.0",
			stdout: "PANE      LABEL   HARNESS  STATE    TAB\n" +
				"aaaa1111  worker  claude   working  agents\n"},
		{name: "every machine, one unreachable", args: []string{"--all-hosts"},
			stdout: "PANE      LABEL                HARNESS  STATE    TAB     HOST\n" +
				"aaaa1111  worker               claude   working  agents  local\n" +
				"bbbb2222  reviewer-on-the-mac  claude   idle     review  mac\n",
			stderr: "rex-agents: desk: connection refused\n"},
		{name: "queue and unread are this machine's alone", args: []string{"--all-hosts", "--json"},
			stdout: `{"agents":[` +
				`{"pane":"block:aaaa1111","session":"session:s","label":"worker","name":"worker","doing":"","tab":"agents","harness":"claude","state":"working","queue":0,"unread":0,"cwd":"/w/repo","session_label":"work","tab_id":"window:w","waiting":false,"working":true,"target":"block:aaaa1111"},` +
				`{"pane":"block:bbbb2222","session":"session:far","label":"reviewer-on-the-mac","name":"reviewer-on-the-mac","doing":"","tab":"review","harness":"claude","state":"idle","cwd":"/f/repo","session_label":"far","tab_id":"window:f","waiting":false,"working":false,"host":"mac","target":"block:bbbb2222@mac","machine":"mac"}` +
				`],"unreachable":[{"host":"desk","error":"connection refused"}]}`,
			stderr: "rex-agents: desk: connection refused\n"},
		{name: "--all-hosts with --host", args: []string{"--all-hosts", "--host", "mac"},
			refused: "--all-hosts lists every machine: leave --host out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, errw := listRig(t)
			out := r.w.(*bytes.Buffer)
			res := r.run(append([]string{"list-agents"}, tc.args...)...)
			if tc.refused != "" {
				if exitCode(res.err) != 1 || res.err.Error() != tc.refused || out.Len() != 0 {
					t.Fatalf("err %v, stdout %q", res.err, out)
				}
				return
			}
			if res.err != nil || errw.String() != tc.stderr {
				t.Fatalf("err %v, stderr %q", res.err, errw)
			}
			got, want := out.String(), tc.stdout
			if want[0] == '{' {
				if !reflect.DeepEqual(decode(t, got), decode(t, want)) {
					t.Fatalf("got %s", got)
				}
			} else if got != want {
				t.Fatalf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}
