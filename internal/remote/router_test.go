package remote

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func routed(t *testing.T, answer func(Call) (Reply, error)) (Router, *Fake) {
	t.Helper()
	r := newRig(map[string]config.Host{"b": {Server: "b.example"}}, []ListedHost{{Label: "b2", Endpoints: []string{"e"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "b.example": id("hb", "i1"), "b2": id("hb", "i1")})
	peer := &Fake{Answer: answer}
	return Router{Next: peer, Directory: r.dir}, peer
}

func machineB(t *testing.T, r Router) Dest {
	t.Helper()
	if kept, _ := r.Directory.Routes.Load(context.Background()); len(kept) == 0 {
		r.Directory.Meet(context.Background(), mustEntries(t, r.Directory), ListUnknown())
	}
	m, found, err := r.Directory.Machine(context.Background(), "b")
	if err != nil || !found {
		t.Fatalf("%v %v", found, err)
	}
	return mustDest(t, m)
}

func servers(calls []Call) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c.To.Server+"/"+c.To.ID)
	}
	return out
}

func TestRouterTriesTheMachinesNextRouteOnlyAfterNothingRan(t *testing.T) {
	r, peer := routed(t, func(c Call) (Reply, error) {
		if c.To.Server == "b.example" {
			return Reply{}, &UnreachableError{Err: &NoReplyError{Host: "b", Status: 1}}
		}
		return Reply{Stdout: "ok"}, nil
	})
	reply, err := r.Call(context.Background(), machineB(t, r), Origin{}, []string{"list-agents"})
	if err != nil || reply.Stdout != "ok" {
		t.Fatalf("%+v %v", reply, err)
	}
	if got := servers(peer.Calls()); !reflect.DeepEqual(got, []string{"b.example/hb", "b2/hb"}) {
		t.Fatalf("%v", got)
	}
	// The route that failed is tried last next time.
	if got := machineB(t, r).Routes; got[0] != "b2" {
		t.Fatalf("routes %v", got)
	}
}

func TestRouterDoesNotMoveOnAfterACallThatMayHaveRun(t *testing.T) {
	r, peer := routed(t, func(Call) (Reply, error) { return Reply{}, ErrUnknownOutcome })
	_, err := r.Call(context.Background(), machineB(t, r), Origin{}, nil)
	if !errors.Is(err, ErrUnknownOutcome) || len(peer.Calls()) != 1 {
		t.Fatalf("%v after %d calls", err, len(peer.Calls()))
	}
}

func TestRouterFailsWithTheLastErrorWhenEveryRouteIsUnreachable(t *testing.T) {
	r, _ := routed(t, func(Call) (Reply, error) { return Reply{}, &UnreachableError{Err: &NoReplyError{Host: "b"}} })
	if _, err := r.Call(context.Background(), machineB(t, r), Origin{}, nil); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("%v", err)
	}
}

func answersOnlyAs(host string) func(Call) (Reply, error) {
	return func(c Call) (Reply, error) {
		if c.To.ID != host {
			return Reply{}, ErrOtherMachine
		}
		return Reply{Stdout: "ok"}, nil
	}
}

func TestATypedNameReachesTheMachineItMeansAfterItsIDChanged(t *testing.T) {
	r, peer := routed(t, answersOnlyAs("hnew"))
	to := machineB(t, r)
	for _, server := range []string{"b.example", "b2"} {
		r.Directory.Hosts.(*Fake).IDs[server] = id("hnew", "i9")
	}
	reply, err := r.Call(context.Background(), to, Origin{}, nil)
	if err != nil || reply.Stdout != "ok" {
		t.Fatalf("%+v %v", reply, err)
	}
	if got := servers(peer.Calls()); got[len(got)-1] != "b.example/hnew" {
		t.Fatalf("%v", got)
	}
	again, err := r.Call(context.Background(), machineB(t, r), Origin{}, nil)
	if err != nil || again.Stdout != "ok" || len(peer.Calls()) != 3 {
		t.Fatalf("a second call must go straight to the new id: %v after %d calls", err, len(peer.Calls()))
	}
}

func TestAnIDThatChangedFailsAndIsNotCalledAgain(t *testing.T) {
	r, peer := routed(t, func(Call) (Reply, error) { return Reply{}, ErrOtherMachine })
	to := machineB(t, r)
	to.Asked = AskedByID
	for _, server := range []string{"b.example", "b2"} {
		r.Directory.Hosts.(*Fake).IDs[server] = id("hx", "i9")
	}
	_, err := r.Call(context.Background(), to, Origin{}, nil)
	var changed *ChangedError
	if !errors.As(err, &changed) || err.Error() != "b is now a different machine" {
		t.Fatalf("%v", err)
	}
	if n := len(peer.Calls()); n != 1 {
		t.Fatalf("the changed machine was called %d times", n)
	}
}

func TestAnIDWhoseRouteNowReachesAnotherMachineIsCalledAtItsOtherLabel(t *testing.T) {
	r, peer := routed(t, func(c Call) (Reply, error) {
		if c.To.Server == "b.example" {
			return Reply{}, ErrOtherMachine
		}
		return Reply{Stdout: "ok"}, nil
	})
	to := machineB(t, r)
	to.Asked = AskedByID
	r.Directory.Hosts.(*Fake).IDs["b.example"] = id("hx", "i9")
	reply, err := r.Call(context.Background(), to, Origin{}, nil)
	if err != nil || reply.Stdout != "ok" {
		t.Fatalf("%+v %v", reply, err)
	}
	if got := servers(peer.Calls()); !reflect.DeepEqual(got, []string{"b.example/hb", "b2/hb"}) {
		t.Fatalf("%v", got)
	}
}

func TestATypedNameThatStillReachesAnotherMachineFailsAfterOneMoreCall(t *testing.T) {
	r, peer := routed(t, func(Call) (Reply, error) { return Reply{}, ErrOtherMachine })
	to := machineB(t, r)
	r.Directory.Hosts.(*Fake).IDs["b.example"] = id("hx", "i9")
	_, err := r.Call(context.Background(), to, Origin{}, nil)
	var changed *ChangedError
	if !errors.As(err, &changed) || len(peer.Calls()) != 2 {
		t.Fatalf("%v after %d calls", err, len(peer.Calls()))
	}
}

func TestRouterRunsAHostWithNoIDAsItIs(t *testing.T) {
	peer := &Fake{}
	r := Router{Next: peer}
	if _, err := r.Call(context.Background(), Dest{Name: "x", Server: "x"}, Origin{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := servers(peer.Calls()); !reflect.DeepEqual(got, []string{"x/"}) {
		t.Fatalf("%v", got)
	}
}

func TestClonesTypedOneAtATimeAreNeverJoined(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}, {Label: "c"}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("h", "i1"), "c": id("h", "i2")})
	peer := &Fake{Answer: func(c Call) (Reply, error) {
		if c.To.Server == "c" {
			return Reply{}, &UnreachableError{Err: &NoReplyError{Host: "c"}}
		}
		return Reply{Stdout: "ran on " + c.To.Server}, nil
	}}
	router := Router{Next: peer, Directory: r.dir}
	ctx := context.Background()
	for _, name := range []string{"b", "c"} {
		if _, found, err := r.dir.Machine(ctx, name); err != nil || !found {
			t.Fatalf("%s: %v %v", name, found, err)
		}
	}
	if b, _, _ := r.dir.Machine(ctx, "b"); b.ID != "" {
		t.Fatalf("b is used by its name once another route gave its id: %+v", b)
	}
	r.fake.NoAnswer = map[string]error{"c": errors.New("stopped")}
	c, _, err := r.dir.Machine(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.Call(ctx, mustDest(t, c), Origin{}, nil); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("%v", err)
	}
	if got := servers(peer.Calls()); !reflect.DeepEqual(got, []string{"c/"}) {
		t.Fatalf("called %v: a command for c may go to c alone", got)
	}
	for range 2 {
		if m, found, err := r.dir.Machine(ctx, "h"); found {
			t.Fatalf("the shared id named %+v (%v)", m, err)
		}
	}
}
