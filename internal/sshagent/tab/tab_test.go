package tab_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent/tab"
)

// recorder keeps the spec of each pane it creates.
type recorder struct {
	*fake.Fake
	specs []backend.PaneSpec
}

func (r *recorder) CreatePane(ctx context.Context, spec backend.PaneSpec) (backend.PaneRef, error) {
	r.specs = append(r.specs, spec)
	return r.Fake.CreatePane(ctx, spec)
}

func TestStartOpensATabInTheCallersSession(t *testing.T) {
	be := &recorder{Fake: fake.New()}
	self := backend.PaneRef{Host: "local", Session: "session:s", Pane: "block:orch"}
	be.AddPane(self, "orch", 1)
	be.SetSelf(self)
	env := map[string]string{"REX_AGENTS_CONFIG": "/c.toml"}
	where, err := tab.Tab{Backend: be, Program: "/bin/rex-agents", Env: env}.Start(context.Background(), remote.Dest{Name: "mac", Server: "mac.example"}, "block:new")
	want := []backend.PaneSpec{{
		Session: "session:s", TabLabel: "ssh-agent@mac", Label: "ssh-agent@mac", Env: env,
		Argv: []string{"/bin/rex-agents", "forward-ssh-agent", "--host", "mac", "-w", "block:new"},
	}}
	if err != nil || where != "ssh-agent@mac" || !reflect.DeepEqual(be.specs, want) {
		t.Fatalf("%q, %v, specs %+v", where, err, be.specs)
	}
}

func TestStartOutsideASessionOpensNothing(t *testing.T) {
	be := &recorder{Fake: fake.New()}
	_, err := tab.Tab{Backend: be, Program: "/bin/rex-agents"}.Start(context.Background(), remote.Dest{Name: "mac"}, "block:new")
	if !errors.Is(err, tab.ErrNoSession) || len(be.specs) != 0 {
		t.Fatalf("%v, specs %+v", err, be.specs)
	}
}
