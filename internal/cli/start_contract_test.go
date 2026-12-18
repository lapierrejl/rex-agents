package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func TestStartAgentPrintsTheOutcomeForPeople(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rec    *backend.StatusRecord
		screen func(t *testing.T) backend.Screen
		want   string
		exit   int
	}{
		{"ready", rec("claude-code", "idle"), func(t *testing.T) backend.Screen { return screenFile(t, "claude_ready.vt") },
			"ready: claude in pane pane1 (CE-1)\nargv: claude\n", 0},
		{"trust", rec("claude-code", "blocked"), func(t *testing.T) backend.Screen { return screenFile(t, "claude_trust.vt") },
			"trust_prompt: claude in pane pane1 (CE-1)\nargv: claude\n" +
				"the folder trust dialog is waiting; nothing was typed into it (set dialogs.trust = \"accept\" for this agent to have it accepted)\n", 1},
		{"not logged in", nil, func(*testing.T) backend.Screen { return rex.ParseVT("Not logged in") },
			"not_logged_in: claude in pane pane1 (CE-1)\nargv: claude\nthe agent is not logged in\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.be.status, r.be.screen = tc.rec, tc.screen(t)
			res := r.run("start-agent", "claude", "--name", "CE-1", "--cwd", "/w")
			if res.out != tc.want {
				t.Fatalf("got\n%q\nwant\n%q", res.out, tc.want)
			}
			if exitCode(res.err) != tc.exit {
				t.Fatalf("exit %d, err %v", exitCode(res.err), res.err)
			}
			if res.err != nil && res.err.Error() != "" {
				t.Fatalf("the result is already printed; the error must add nothing: %q", res.err)
			}
		})
	}
}

func TestStartAgentJSONHasExactlyTheResultFields(t *testing.T) {
	r := newRig(t)
	r.be.status, r.be.screen = rec("claude-code", "idle"), screenFile(t, "claude_ready.vt")
	m := decode(t, r.run("start-agent", "claude", "--name", "CE-1", "--cwd", "/w", "--json").out)
	var got []string
	for k := range m {
		got = append(got, k)
	}
	sort.Strings(got)
	if want := []string{"argv", "harness", "name", "outcome", "pane", "session", "tab"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v, want %v", got, want)
	}
	if m["pane"] != "pane1" || m["harness"] != "claude" {
		t.Fatalf("%v", m)
	}
}

// TestStartAgentWarnsOnStderrBeforeStarting: the watcher warning goes to
// stderr, before the pane is created, even when the start then fails.
func TestStartAgentWarnsOnStderrBeforeStarting(t *testing.T) {
	r := newRig(t)
	r.be.status, r.be.screen = rec("claude-code", "idle"), screenFile(t, "claude_ready.vt")
	var stderr bytes.Buffer
	r.errw = &stderr
	created := -1
	r.deps.EnsureWatcher = func(_ context.Context, w io.Writer) {
		created = len(r.be.created)
		fmt.Fprint(w, "W\n")
	}
	res := r.run("start-agent", "claude", "--name", "CE-1", "--cwd", "/w", "--json")
	if res.err != nil || decode(t, res.out)["outcome"] != "ready" {
		t.Fatalf("%v\n%s", res.err, res.out)
	}
	if stderr.String() != "W\n" || created != 0 {
		t.Fatalf("stderr %q, panes created before the warning %d", stderr.String(), created)
	}

	stderr.Reset()
	res = r.run("start-agent", "cursor", "--name", "x", "--cwd", "/w")
	if res.err == nil || res.out != "" || stderr.String() != "W\n" {
		t.Fatalf("err %v, stdout %q, stderr %q", res.err, res.out, stderr.String())
	}
}

func TestStartAgentRefusalsAndTheirMessages(t *testing.T) {
	res := newRig(t).run("start-agent", "cursor", "--name", "x", "--cwd", "/w")
	if exitCode(res.err) != 1 || res.err.Error() != `unknown harness "cursor" (configured: claude, codex, omp)` || res.out != "" {
		t.Fatalf("%v %q", res.err, res.out)
	}

	r := newRig(t)
	r.be.Fake = fake.New() // not in a pane
	res = r.run("start-agent", "claude", "--name", "x", "--cwd", "/w")
	if exitCode(res.err) != 1 || res.err.Error() != "not in a Rex pane: pass --session" || res.out != "" {
		t.Fatalf("%v %q", res.err, res.out)
	}

	r = newRig(t)
	r.be.Fake.SetSelfErr(errors.New("server down"))
	res = r.run("start-agent", "claude", "--name", "x", "--cwd", "/w")
	if exitCode(res.err) != -1 || res.err.Error() != "cannot tell which pane this is: server down" || res.out != "" {
		t.Fatalf("%v %q", res.err, res.out)
	}
}

// noPanes fails CreatePane, as when the server refuses a 65th pane.
type noPanes struct{ *scripted }

func (noPanes) CreatePane(context.Context, backend.PaneSpec) (backend.PaneRef, error) {
	return backend.PaneRef{}, errors.New("limit reached")
}

func TestStartAgentCreatePaneErrorIsReturnedAsIs(t *testing.T) {
	r := newRig(t)
	r.deps.Backend = noPanes{r.be}
	res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	if exitCode(res.err) != -1 || res.err.Error() != "limit reached" || res.out != "" {
		t.Fatalf("%v %q", res.err, res.out)
	}
}

func TestStartAgentTrustAnswererErrors(t *testing.T) {
	r, k := claudeTrustRig(t, config.TrustAccept, 2)
	r.deps.Dialogs.Lock = func(context.Context, string) (func(), error) { return nil, errors.New("lock refused") }
	res := r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	if exitCode(res.err) != -1 || res.err.Error() != "lock refused" || res.out != "" {
		t.Fatalf("%v %q", res.err, res.out)
	}
	if got := keys(k.Fake); len(got) != 0 {
		t.Fatalf("keys %v after the answerer failed", got)
	}

	r, k = claudeTrustRig(t, config.TrustAccept, 2)
	r.deps.Dialogs.Lock = func(ctx context.Context, name string) (func(), error) {
		ref := backend.PaneRef{Host: "local", Session: sess, Pane: strings.TrimPrefix(name, "dialog-")}
		return func() {}, k.Fake.ClosePane(ctx, ref)
	}
	res = r.run("start-agent", "claude", "--name", "x", "--cwd", "/w", "--json")
	if got := decode(t, res.out)["outcome"]; got != "exited" || exitCode(res.err) != 1 {
		t.Fatalf("outcome %v, err %v", got, res.err)
	}
}
