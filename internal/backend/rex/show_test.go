package rex

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// showRex is a Runner for one server: its clients, and what each answers a client.perform with.
type showRex struct {
	node    string
	clients []string
	answers map[string]string // by client id; absent is success
	asked   []string
	server  []string
}

func (s *showRex) Stream(context.Context, ...string) (Stream, error) { return nil, nil }

func (s *showRex) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	if args[0] == "-S" {
		s.server = append(s.server, args[1])
		args = args[2:]
	} else {
		s.server = append(s.server, "")
	}
	switch args[2] {
	case "server.whoami":
		return []byte(`{"principal":{"transport":"tailscale","node":"` + s.node + `"}}`), nil
	case "client.list":
		return []byte(`{"clients":[` + strings.Join(s.clients, ",") + `]}`), nil
	case "client.perform":
		for id, answer := range s.answers {
			if strings.Contains(args[3], `"client_id":"`+id+`"`) {
				s.asked = append(s.asked, id)
				if answer == stopped {
					return nil, &StoppedError{Args: args, After: time.Second, Cause: context.DeadlineExceeded}
				}
				if answer == "" {
					return []byte(`{}`), nil
				}
				return nil, &ExitError{Args: args, Code: 1, Stderr: answer}
			}
		}
		return nil, fmt.Errorf("asked a client that should not be asked: %s", args[3])
	}
	return nil, fmt.Errorf("unexpected %q", args)
}

// stopped is an answer that never comes: the call is ended at its timeout.
const stopped = "stopped"

func client(id, transport, node, label, state string) string {
	return fmt.Sprintf(`{"client_id":%q,"connection_state":%q,"info":{"kind":"app","label":%q,"platform":"macos","version":"1.0.1"},"principal":{"transport":%q,"node":%q}}`,
		id, state, label, transport, node)
}

func TestShow(t *testing.T) {
	const declined = "Error: no window (status=501 code=not_supported)"
	for _, tc := range []struct {
		name    string
		server  string
		noNode  bool
		clients []string
		answers map[string]string
		asked   []string
		want    string // in the error; empty is success
	}{
		{name: "here: only an app on the unix socket is ours",
			clients: []string{client("far", "tailscale", "phone", "phone", ""), client("mine", "unix", "", "mac", "")},
			answers: map[string]string{"mine": ""}, asked: []string{"mine"}},
		{name: "another machine: only an app from the device it sees us as", server: "work",
			clients: []string{client("theirs", "unix", "", "work", ""), client("phone", "tailscale", "phone", "phone", ""), client("mine", "tailscale", "laptop", "mac", "")},
			answers: map[string]string{"mine": ""}, asked: []string{"mine"}},
		{name: "another machine that gives us no device asks no app", server: "work", noNode: true,
			clients: []string{client("theirs", "unix", "", "work", "")},
			answers: map[string]string{"theirs": ""},
			want:    "does not see this machine as a Tailscale device"},
		{name: "the second connection has the window",
			clients: []string{client("one", "unix", "", "mac", ""), client("two", "unix", "", "mac", ""), client("three", "unix", "", "mac", "")},
			answers: map[string]string{"one": declined, "two": "", "three": ""}, asked: []string{"one", "two"}},
		{name: "no connection has a window",
			clients: []string{client("one", "unix", "", "mac", "")},
			answers: map[string]string{"one": declined}, asked: []string{"one"},
			want: "none of the Rex app's 1 connections could switch sessions"},
		{name: "a lost connection is not asked",
			clients: []string{client("gone", "unix", "", "mac", "lost"), client("one", "unix", "", "mac", "connected")},
			answers: map[string]string{"one": ""}, asked: []string{"one"}},
		{name: "no app at all", want: "no Rex app on this machine is connected"},
		{name: "no app of ours", server: "work",
			clients: []string{client("phone", "tailscale", "phone", "phone", "")},
			want:    "no Rex app on this machine is connected"},
		{name: "two different apps",
			clients: []string{client("one", "unix", "", "mac", ""), client("two", "unix", "", "beta", "")},
			want:    "more than one Rex app on this machine could show it (mac macos 1.0.1; beta macos 1.0.1), so none was asked"},
		{name: "a refusal stops, in Rex's words",
			clients: []string{client("one", "unix", "", "mac", ""), client("two", "unix", "", "mac", "")},
			answers: map[string]string{"one": "Error: Rex.app is not accepting actions. Turn on Remote Control in its Settings under General. (status=403 code=refused)", "two": ""}, asked: []string{"one"},
			want: "Rex.app is not accepting actions. Turn on Remote Control in its Settings under General. (status=403 code=refused)"},
		{name: "a timeout stops",
			clients: []string{client("one", "unix", "", "mac", ""), client("two", "unix", "", "mac", "")},
			answers: map[string]string{"one": "Error: the client did not answer (status=504 code=timeout)", "two": ""}, asked: []string{"one"},
			want: "code=timeout"},
		{name: "a call that times out, without its command line",
			clients: []string{client("one", "unix", "", "mac", "")},
			answers: map[string]string{"one": stopped}, asked: []string{"one"},
			want: "the Rex app did not switch: it did not answer"},
		{name: "rex ended with nothing to say",
			clients: []string{client("one", "unix", "", "mac", "")},
			answers: map[string]string{"one": "\n"}, asked: []string{"one"},
			want: "the Rex app did not switch: it did not answer"},
		{name: "the app not finding the session is its answer, not a closed pane",
			clients: []string{client("one", "unix", "", "mac", "")},
			answers: map[string]string{"one": `Error: session was not found on this server (status=404 code=not_found)`}, asked: []string{"one"},
			want: "session was not found on this server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &showRex{node: "laptop", clients: tc.clients, answers: tc.answers}
			if tc.noNode {
				s.node = ""
			}
			var be backend.Backend = New(s, testOptions, func(string) string { return "" })
			if tc.server != "" {
				be = be.(*Backend).Server(tc.server)
			}
			err := be.Show(context.Background(), pane, "window:w", time.Second)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "client_id") {
				t.Errorf("the message carries the command line: %v", err)
			}
			if !reflect.DeepEqual(s.asked, tc.asked) {
				t.Errorf("asked %q, want %q", s.asked, tc.asked)
			}
			for _, to := range s.server {
				if to != tc.server {
					t.Errorf("a call went to %q, want %q", to, tc.server)
				}
			}
		})
	}
}

func TestShowSelectsTheSessionAndTab(t *testing.T) {
	want := `{"action":"session.select","args":{"session_id":"` + pane.Session + `","window_id":"window:w"},"client_id":"one","origin":"api","timeout_ms":5000}`
	s := &scripted{rules: []rule{
		{has: []string{"client.list"}, out: `{"clients":[` + client("one", "unix", "", "mac", "") + `]}`},
		{has: []string{"client.perform", want}, out: `{}`},
	}}
	if err := newBackend(s).Show(context.Background(), pane, "window:w", 5*time.Second); err != nil {
		t.Fatal(err)
	}
}
