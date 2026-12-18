package remote

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func id(host, instance string) backend.ServerID {
	return backend.ServerID{Host: host, Instance: instance}
}

type rig struct {
	dir    Directory
	fake   *Fake
	routes *MemoryRoutes
}

func newRig(hosts map[string]config.Host, listing []ListedHost, ids map[string]backend.ServerID) rig {
	cfg := config.Defaults()
	cfg.Host.Name = "me"
	cfg.Hosts = hosts
	f := &Fake{Listing: listing, IDs: ids}
	r := &MemoryRoutes{}
	return rig{Directory{Config: cfg, Hosts: f, Routes: r}, f, r}
}

func TestAKeyedNameIsAskedOnceAndThenKnownByItsID(t *testing.T) {
	r := newRig(map[string]config.Host{"box": {Server: "box.example"}}, nil,
		map[string]backend.ServerID{"": id("me", "i0"), "box.example": id("h-box", "i1")})
	for range 2 {
		m, found, err := r.dir.Machine(context.Background(), "BOX")
		if err != nil || !found || m.ID != "h-box" || m.Name != "box" {
			t.Fatalf("%+v %v %v", m, found, err)
		}
	}
	if got := r.fake.Identified(); !reflect.DeepEqual(got, []string{"box.example", ""}) && !reflect.DeepEqual(got, []string{"", "box.example"}) {
		t.Fatalf("asked %v: the second lookup must come from what was learned", got)
	}
	if r.fake.LabelsCalls() != 0 {
		t.Fatalf("the host list was read %d times for a name in [hosts]", r.fake.LabelsCalls())
	}
}

func TestTwoLabelsOfOneServerAreOneMachineUnderTheShorterName(t *testing.T) {
	listing := []ListedHost{{Label: "mac-one", Endpoints: []string{"a"}}, {Label: "wm", Endpoints: []string{"b"}}}
	r := newRig(nil, listing, map[string]backend.ServerID{"": id("me", "i0"), "mac-one": id("h", "i1"), "wm": id("h", "i1")})
	meetings := r.dir.Meet(context.Background(), mustEntries(t, r.dir), ListUnknown())
	if len(meetings) != 1 || meetings[0].Machine.Name != "wm" || meetings[0].Machine.ID != "h" {
		t.Fatalf("%+v", meetings)
	}
	for _, typed := range []string{"mac-one", "wm", "h"} {
		m, found, err := r.dir.Machine(context.Background(), typed)
		if err != nil || !found || m.Name != "wm" || len(m.Routes) != 2 {
			t.Fatalf("%s: %+v %v %v", typed, m, found, err)
		}
	}
}

func mustEntries(t *testing.T, d Directory) []Entry {
	t.Helper()
	e, err := d.Entries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestALabelMovedToAnotherEndpointIsNoLongerTheCachedMachine(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b", Endpoints: []string{"old"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("h-old", "i1")})
	if m, _, _ := r.dir.Machine(context.Background(), "b"); m.ID != "h-old" {
		t.Fatalf("%+v", m)
	}
	r.fake.Listing = []ListedHost{{Label: "b", Endpoints: []string{"new"}}}
	r.fake.IDs["b"] = id("h-new", "i2")
	if m, _, _ := r.dir.Machine(context.Background(), "b"); m.ID != "h-new" {
		t.Fatalf("a label that moved to another endpoint kept its old id: %+v", m)
	}
}

func TestTwoServersSharingAHostIDAreNotGivenOne(t *testing.T) {
	listing := []ListedHost{{Label: "a"}, {Label: "b"}}
	r := newRig(nil, listing, map[string]backend.ServerID{"": id("me", "i0"), "a": id("h", "i1"), "b": id("h", "i2")})
	meetings := r.dir.Meet(context.Background(), mustEntries(t, r.dir), ListUnknown())
	if len(meetings) != 2 || meetings[0].Machine.ID != "" || meetings[1].Machine.ID != "" {
		t.Fatalf("%+v", meetings)
	}
	_, found, err := r.dir.Machine(context.Background(), "h")
	var shared *SharedIDError
	if found || !errors.As(err, &shared) || err.Error() != "two machines share the id h" {
		t.Fatalf("a shared id must name neither machine: %v %v", found, err)
	}
	if m, found, _ := r.dir.Machine(context.Background(), "a"); !found || m.ID != "" || m.Name != "a" || mustDest(t, m).Name != "a" {
		t.Fatalf("by its name it is used as typed: %+v", m)
	}
}

func TestALabelOfThisServerIsThisMachineAndAnyOtherMachineWithItsIDIsNot(t *testing.T) {
	listing := []ListedHost{{Label: "self"}, {Label: "clone"}}
	r := newRig(nil, listing, map[string]backend.ServerID{"": id("h", "i0"), "self": id("h", "i0"), "clone": id("h", "i9")})
	m, _, err := r.dir.Machine(context.Background(), "self")
	if err != nil || !m.Self {
		t.Fatalf("%+v %v", m, err)
	}
	c, found, _ := r.dir.Machine(context.Background(), "clone")
	if !found || c.Self || c.ID != "" {
		t.Fatalf("%+v", c)
	}
}

func TestAMachineWithNoStateDirectoryIsUsedByItsName(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "old"}}, map[string]backend.ServerID{"": id("me", "i0"), "old": id("", "i1")})
	m, found, err := r.dir.Machine(context.Background(), "old")
	if err != nil || !found || m.ID != "" || mustDest(t, m).ID != "" {
		t.Fatalf("%+v %v %v", m, found, err)
	}
}

func TestAMachineThatCannotBeAskedIsStillUsedByItsName(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "asleep"}}, map[string]backend.ServerID{"": id("me", "i0")})
	m, found, err := r.dir.Machine(context.Background(), "asleep")
	if err != nil || !found || m.ID != "" || m.Name != "asleep" {
		t.Fatalf("%+v %v %v", m, found, err)
	}
}

func TestTargetSplitsAtTheLastAtOnlyWhenItNamesAMachine(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "far"}}, map[string]backend.ServerID{"": id("me", "i0"), "far": id("h", "i1")})
	ctx := context.Background()
	for _, tc := range []struct {
		q                    string
		host, query, unknown string
	}{
		{"agent", "", "agent", ""},
		{"agent@far", "far", "agent", ""},
		{"agent@FAR", "far", "agent", ""},
		{"agent@me", "", "agent", ""},
		{"a@b@far", "far", "a@b", ""},
		{"who@example", "", "who@example", "example"},
	} {
		tg, _, err := r.dir.Target(ctx, tc.q)
		if err != nil || tg.Host != tc.host || tg.Query != tc.query || tg.Unknown != tc.unknown {
			t.Errorf("%q: %+v %v", tc.q, tg, err)
		}
	}
}

func TestHostIsThisMachineForNothingOrItsOwnNameAndRefusesTheReservedWord(t *testing.T) {
	r := newRig(nil, nil, nil)
	ctx := context.Background()
	for _, name := range []string{"", "ME"} {
		if m, err := r.dir.Host(ctx, name); err != nil || !m.Self {
			t.Errorf("%q: %+v %v", name, m, err)
		}
	}
	if _, err := r.dir.Host(ctx, "local"); !errors.Is(err, ErrReservedHost) {
		t.Fatalf("%v", err)
	}
	if _, err := r.dir.Host(ctx, "nobody"); !errors.Is(err, ErrUnknownHost) {
		t.Fatalf("%v", err)
	}
}

func TestAFailedHostListFailsALookupOfALabel(t *testing.T) {
	r := newRig(nil, nil, nil)
	r.fake.LabelsErr = errors.New("rex is away")
	if _, _, err := r.dir.Machine(context.Background(), "x"); err == nil {
		t.Fatal("a name that is not in [hosts] cannot be looked up without the list")
	}
}

func TestMachineHostCarriesTheIDAndTheRoutesInOrderAndTheKeyedProgram(t *testing.T) {
	keyed := Entry{Host: config.Host{Name: "k", Server: "k.example", Program: []string{"/opt/ra"}}, Keyed: true}
	label := Entry{Host: config.Host{Name: "lbl", Server: "lbl", Program: []string{"ra"}}}
	h := mustDest(t, Machine{ID: "h", Name: "k", Routes: []Entry{keyed, label}})
	want := Dest{Name: "k", Server: "k.example", Program: []string{"/opt/ra"}, ID: "h", Check: CheckID, Routes: []string{"k.example", "lbl"}, Asked: AskedByID}
	if !reflect.DeepEqual(h, want) {
		t.Fatalf("%+v", h)
	}
}

func TestAFullIDIsKnownFromWhatWasLearnedWithoutAskingAgain(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b", Endpoints: []string{"e"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("hb", "i1")})
	ctx := context.Background()
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListUnknown())
	asked := len(r.fake.Identified())
	m, found, err := r.dir.Machine(ctx, "hb")
	if err != nil || !found || m.Name != "b" || len(r.fake.Identified()) != asked {
		t.Fatalf("%+v %v %v, %d new reads", m, found, err, len(r.fake.Identified())-asked)
	}
}

func TestALabelEqualToThisMachinesNameIsShownByIDAndTypedItMeansThisMachine(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "me"}}, map[string]backend.ServerID{"": id("h0", "i0"), "me": id("hb", "i1")})
	ctx := context.Background()
	meetings := r.dir.Meet(ctx, mustEntries(t, r.dir), ListUnknown())
	if len(meetings) != 1 || meetings[0].Machine.Name != "hb" || meetings[0].Machine.Self {
		t.Fatalf("%+v", meetings)
	}
	if m, err := r.dir.Host(ctx, "me"); err != nil || !m.Self {
		t.Fatalf("typed, the name means this machine: %+v %v", m, err)
	}
	if m, err := r.dir.Host(ctx, "hb"); err != nil || m.Self || m.ID != "hb" {
		t.Fatalf("by its id it is the other machine: %+v %v", m, err)
	}
}

func TestWhatWasLearnedIsWrittenOnlyWhenItChanges(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b", Endpoints: []string{"e"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("hb", "i1")})
	ctx := context.Background()
	for range 3 {
		r.dir.Meet(ctx, mustEntries(t, r.dir), ListUnknown())
	}
	if r.routes.Saves != 1 {
		t.Fatalf("saved %d times, want once", r.routes.Saves)
	}
}

func TestACachedRouteThatIsNoLongerListedIsDropped(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "a", Endpoints: []string{"e1"}}, {Label: "b", Endpoints: []string{"e2"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "a": id("h", "i1"), "b": id("h", "i1")})
	ctx := context.Background()
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListUnknown())
	r.fake.Listing = []ListedHost{{Label: "a", Endpoints: []string{"e1"}}}
	m, found, err := r.dir.Machine(ctx, "a")
	if err != nil || !found || len(m.Routes) != 1 || m.Routes[0].Host.Name != "a" {
		t.Fatalf("%+v %v %v", m, found, err)
	}
}

func TestAMachineWhoseOtherRouteAnsweredIsNotReportedUnreachable(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "a", Endpoints: []string{"e1"}}, {Label: "b", Endpoints: []string{"e2"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "a": id("h", "i1"), "b": id("h", "i1")})
	ctx := context.Background()
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListUnknown())
	seen := []Seen{
		{Entry: mustEntries(t, r.dir)[0], ID: id("h", "i1")},
		{Entry: mustEntries(t, r.dir)[1], Err: errors.New("no answer")},
	}
	meetings := r.dir.Learn(ctx, id("me", "i0"), seen, ListUnknown())
	if len(meetings) != 1 || len(meetings[0].Answered) != 1 || len(meetings[0].Failed) != 1 {
		t.Fatalf("%+v", meetings)
	}
}

func TestAnUncachedNameAsksOnlyItsOwnRouteOnce(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "a"}, {Label: "b"}, {Label: "c"}},
		map[string]backend.ServerID{"": id("me", "i0"), "a": id("ha", "i1"), "b": id("hb", "i2"), "c": id("hc", "i3")})
	for range 2 {
		if m, found, err := r.dir.Machine(context.Background(), "b"); err != nil || !found || m.ID != "hb" {
			t.Fatalf("%+v %v %v", m, found, err)
		}
	}
	got := r.fake.Identified()
	n := 0
	for _, s := range got {
		if s == "b" {
			n++
		} else if s != "" {
			t.Fatalf("asked %v: only b may be asked", got)
		}
	}
	if n != 1 {
		t.Fatalf("b was asked %d times in %v, want once", n, got)
	}
}

func TestANameThatGivesNoAnswerIsUsedByItsNameAlone(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "a"}}, map[string]backend.ServerID{"": id("me", "i0")})
	r.fake.NoAnswer = map[string]error{"a": errors.New("no answer")}
	m, found, err := r.dir.Machine(context.Background(), "a")
	if err != nil || !found || m.ID != "" || m.Name != "a" || len(m.Routes) != 1 {
		t.Fatalf("%+v %v %v", m, found, err)
	}
}

func TestTheNameTypedIsTheNameOfTheHostEvenWhenAnotherRouteIsShown(t *testing.T) {
	r := newRig(map[string]config.Host{"bk": {Server: "bk.example"}}, []ListedHost{{Label: "longname", Endpoints: []string{"e"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "bk.example": id("hb", "i1"), "longname": id("hb", "i1")})
	ctx := context.Background()
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListUnknown())
	m, _, err := r.dir.Machine(ctx, "longname")
	if err != nil || m.Name != "bk" || mustDest(t, m).Name != "longname" || mustDest(t, m).Asked != AskedByName {
		t.Fatalf("shown %q, host %+v %v", m.Name, mustDest(t, m), err)
	}
	byID, _, _ := r.dir.Machine(ctx, "hb")
	if mustDest(t, byID).Name != "bk" || mustDest(t, byID).Asked == AskedByName {
		t.Fatalf("by its id it uses its printed name: %+v", mustDest(t, byID))
	}
}

func TestAnUnreadableCacheIsEmptyAndTold(t *testing.T) {
	r := newRig(map[string]config.Host{"box": {Server: "box.example"}}, nil,
		map[string]backend.ServerID{"": id("me", "i0"), "box.example": id("h-box", "i1")})
	r.dir.Routes = brokenRoutes{}
	var told []error
	r.dir.Warn = func(err error) { told = append(told, err) }
	m, found, err := r.dir.Machine(context.Background(), "box")
	if err != nil || !found || m.ID != "h-box" {
		t.Fatalf("%+v %v %v", m, found, err)
	}
	if len(told) == 0 {
		t.Fatal("nobody was told")
	}
}

type brokenRoutes struct{}

func (brokenRoutes) Load(context.Context) ([]CachedMachine, error) { return nil, errors.New("corrupt") }
func (brokenRoutes) Save(context.Context, []CachedMachine) error   { return errors.New("read-only") }

func TestRoutesRenamedAwayAreDroppedFromWhatIsKept(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b1", Endpoints: []string{"e"}}, {Label: "b2", Endpoints: []string{"e2"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "b1": id("hb", "i1"), "b2": id("hb", "i1"), "b9": id("hb", "i1")})
	ctx := context.Background()
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListedAs(mustEntries(t, r.dir)))
	r.fake.Listing = []ListedHost{{Label: "b9", Endpoints: []string{"e"}}, {Label: "b2", Endpoints: []string{"e2"}}}
	entries := mustEntries(t, r.dir)
	r.dir.Meet(ctx, entries[:1], ListedAs(entries))
	saved, _ := r.routes.Load(ctx)
	for _, c := range saved {
		for _, route := range c.Routes {
			if route.Route == "b1" {
				t.Fatalf("b1 is no longer listed but is kept: %+v", saved)
			}
		}
	}
}

func TestAnIDLearnedFromOneRouteNamesItsMachineWithNoNewRead(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}, {Label: "c"}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("h", "i1"), "c": id("h2", "i2")})
	ctx := context.Background()
	if m, _, err := r.dir.Machine(ctx, "b"); err != nil || m.ID != "h" {
		t.Fatalf("%+v %v", m, err)
	}
	asked := len(r.fake.Identified())
	m, found, err := r.dir.Machine(ctx, "h")
	if !found || err != nil || m.Name != "b" {
		t.Fatalf("%+v %v %v", m, found, err)
	}
	if got := r.fake.Identified()[asked:]; len(got) != 0 {
		t.Fatalf("asked %v: a kept id that nothing contradicts names its machine", got)
	}
}

func TestAnIDLearnedFromOneRouteIsSharedOnceAnotherRouteAnswersWithIt(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}, {Label: "c"}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("h", "i1"), "c": id("h", "i2")})
	ctx := context.Background()
	if m, _, err := r.dir.Machine(ctx, "b"); err != nil || m.ID != "h" {
		t.Fatalf("%+v %v", m, err)
	}
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListedAs(mustEntries(t, r.dir)))
	_, found, err := r.dir.Machine(ctx, "h")
	var shared *SharedIDError
	if found || !errors.As(err, &shared) {
		t.Fatalf("an id two routes answered with names neither: %v %v", found, err)
	}
}

func TestARenamedLabelKeepsItsIDWhenTheOldOneIsNoLongerListed(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "old", Endpoints: []string{"e"}}},
		map[string]backend.ServerID{"": id("me", "i0"), "old": id("h", "i1"), "new": id("h", "i1")})
	ctx := context.Background()
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListedAs(mustEntries(t, r.dir)))
	r.fake.Listing = []ListedHost{{Label: "new", Endpoints: []string{"e"}}}
	if m, _, err := r.dir.Machine(ctx, "new"); err != nil || m.ID != "h" {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestACloneThatWasFixedLeavesTheOtherItsIDAtTheNextRead(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}, {Label: "c"}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("h", "i1"), "c": id("h", "i2")})
	ctx := context.Background()
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListedAs(mustEntries(t, r.dir)))
	r.fake.IDs["c"] = id("h2", "i2")
	r.dir.Meet(ctx, mustEntries(t, r.dir), ListedAs(mustEntries(t, r.dir)))
	if m, _, err := r.dir.Machine(ctx, "b"); err != nil || m.ID != "h" {
		t.Fatalf("a read that saw c answer h2 still kept b from h: %+v %v", m, err)
	}
}

// mustDest is m's Dest, which the test needs to have one.
func mustDest(t *testing.T, m Machine) Dest {
	t.Helper()
	d, err := m.Dest()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestHostNamedChecksTheIDItsNameIsKnownBy(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}, {Label: "here"}},
		map[string]backend.ServerID{"": id("me", "i0"), "b": id("h-b", "i1"), "here": id("me", "i0")})
	to, found, err := r.dir.HostNamed(context.Background(), "B")
	if err != nil || !found || to.ID != "h-b" || to.Check != CheckID || to.Server != "b" {
		t.Fatalf("%+v %v %v", to, found, err)
	}
	if _, _, err := r.dir.HostNamed(context.Background(), "here"); !errors.Is(err, ErrThisMachine) {
		t.Fatalf("a label for this very server: %v", err)
	}
}
