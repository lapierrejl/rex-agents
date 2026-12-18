package remote

import (
	"errors"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func entry(name string, keyed bool) Entry {
	return Entry{Host: config.Host{Name: name, Server: name}, Keyed: keyed}
}

func answer(name, host, instance string) Seen {
	return Seen{Entry: entry(name, false), ID: backend.ServerID{Host: host, Instance: instance}}
}

func names(cs []cluster) [][]string {
	var out [][]string
	for _, c := range cs {
		var n []string
		for _, s := range c.seen {
			n = append(n, s.Entry.Host.Name)
		}
		out = append(out, n)
	}
	return out
}

func TestAServerAnswersAsTheMachineWithItsHostID(t *testing.T) {
	seen := backend.ServerID{Host: "h", Instance: "i"}
	for _, tc := range []struct {
		name string
		to   Dest
		want bool
	}{
		{"its id", Dest{ID: "h", Check: CheckID}, true},
		{"another id", Dest{ID: "g", Check: CheckID}, false},
		{"nothing checked", Dest{ID: "g", Check: CheckNone}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AnswersAs(tc.to, seen); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSameServerNeedsTheSameInstanceOfTheSameHost(t *testing.T) {
	a := backend.ServerID{Host: "h", Instance: "i"}
	for _, tc := range []struct {
		name string
		b    backend.ServerID
		want bool
	}{
		{"same", a, true},
		{"restarted", backend.ServerID{Host: "h", Instance: "j"}, false},
		{"a copy of the state directory", backend.ServerID{Host: "h", Instance: "j"}, false},
		{"another host", backend.ServerID{Host: "g", Instance: "i"}, false},
	} {
		if got := SameServer(a, tc.b); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	if SameServer(backend.ServerID{}, backend.ServerID{}) {
		t.Error("two servers that gave nothing are not one")
	}
}

func TestInFrontMatchesOnlyAnInstanceThatWasRead(t *testing.T) {
	seen := backend.ServerID{Host: "h", Instance: "i"}
	if !InFront("i", seen) || InFront("j", seen) || InFront("", seen) || InFront("", backend.ServerID{}) {
		t.Fatal("front must equal the instance seen, and an empty one matches nothing")
	}
}

func TestGroupPutsTwoLabelsOfOneServerTogether(t *testing.T) {
	got := group([]Seen{answer("a", "h1", "i1"), answer("b", "h2", "i2"), answer("c", "h1", "i1")}, backend.ServerID{Host: "me", Instance: "x"})
	if want := [][]string{{"a", "c"}, {"b"}}; !reflect.DeepEqual(names(got), want) {
		t.Fatalf("%v", names(got))
	}
	if got[0].id != "h1" || got[1].id != "h2" {
		t.Fatalf("ids %q %q", got[0].id, got[1].id)
	}
}

func TestGroupDoesNotUseAHostIDTwoServersShare(t *testing.T) {
	got := group([]Seen{answer("a", "h", "i1"), answer("b", "h", "i2")}, backend.ServerID{})
	if len(got) != 2 || got[0].id != "" || got[1].id != "" {
		t.Fatalf("%+v", got)
	}
}

func TestGroupDoesNotUseOurOwnHostIDForAnotherServer(t *testing.T) {
	got := group([]Seen{answer("clone", "h", "i2")}, backend.ServerID{Host: "h", Instance: "i1"})
	if got[0].id != "" || got[0].self {
		t.Fatalf("%+v", got[0])
	}
}

func TestGroupRecognisesOurOwnServerByBothIDs(t *testing.T) {
	got := group([]Seen{answer("me", "h", "i1")}, backend.ServerID{Host: "h", Instance: "i1"})
	if !got[0].self || got[0].id != "h" {
		t.Fatalf("%+v", got[0])
	}
}

func TestGroupKeepsAnAnswerThatFailedOrGaveNoIDAlone(t *testing.T) {
	failed := Seen{Entry: entry("down", false), Err: errors.New("no answer")}
	got := group([]Seen{failed, answer("old", "", "")}, backend.ServerID{})
	if len(got) != 2 || got[0].id != "" || got[1].id != "" {
		t.Fatalf("%+v", got)
	}
}

func TestGroupGivesAServerWithNoStateDirectoryAnInstanceButNoID(t *testing.T) {
	got := group([]Seen{answer("a", "", "i1"), answer("b", "", "i1")}, backend.ServerID{})
	if len(got) != 1 || got[0].id != "" || len(got[0].seen) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestShownNameIsTheKeyThenTheShortestLabelThenAlphabetical(t *testing.T) {
	for _, tc := range []struct {
		routes []Entry
		want   string
	}{
		{[]Entry{entry("mac-one", false), entry("mac", true)}, "mac"},
		{[]Entry{entry("mac-one", false), entry("wm", false)}, "wm"},
		{[]Entry{entry("bb", false), entry("aa", false)}, "aa"},
		{[]Entry{entry("zz", true), entry("bb", true)}, "bb"},
	} {
		if got := shownName(tc.routes); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.routes, got, tc.want)
		}
	}
}

func TestRouteOrderIsKeyTypedRestAndDownLast(t *testing.T) {
	routes := []Entry{entry("c", false), entry("a", false), entry("k", true), entry("b", false)}
	down := func(e Entry) bool { return e.Host.Name == "k" }
	var got []string
	for _, e := range routeOrder(routes, "B", down) {
		got = append(got, e.Host.Name)
	}
	if want := []string{"b", "a", "c", "k"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	got = nil
	for _, e := range routeOrder(routes, "c", func(Entry) bool { return false }) {
		got = append(got, e.Host.Name)
	}
	if want := []string{"k", "c", "a", "b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}
