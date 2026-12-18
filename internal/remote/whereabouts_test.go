package remote

import (
	"errors"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/config"
)

func TestLocateTable(t *testing.T) {
	b := Entry{Host: config.Host{Name: "b", Server: "b"}, Endpoints: []string{"eb"}}
	c := Entry{Host: config.Host{Name: "c", Server: "c"}, Endpoints: []string{"ec"}}
	answered := func(host string, e Entry) Meeting {
		return Meeting{Machine: Machine{ID: host, Routes: []Entry{e}}, Answered: []Seen{{Entry: e, ID: id(host, "i-"+host)}}}
	}
	failed := func(e Entry) Meeting {
		return Meeting{Machine: Machine{Routes: []Entry{e}}, Failed: []Seen{{Entry: e, Err: errors.New("no answer")}}}
	}
	keptAs := func(host string, e Entry, endpoints ...string) CachedMachine {
		return CachedMachine{ID: host, Routes: []CachedRoute{{Route: e.route(), Endpoints: endpoints}}}
	}
	cases := []struct {
		name, q  string
		meetings []Meeting
		cached   []CachedMachine
		want     Place
	}{
		{"answered with the id", "h", []Meeting{answered("h", b), failed(c)}, nil, Found},
		{"two machines answered with it", "h", []Meeting{{Shared: "h", Answered: []Seen{{Entry: b}}}, answered("h2", c)}, nil, Shared},
		{"a route gave no answer and was never kept", "h", []Meeting{answered("h2", b), failed(c)}, nil, Unheard},
		{"a route gave no answer and was kept with the id", "h", []Meeting{answered("h2", b), failed(c)}, []CachedMachine{keptAs("h", c, "ec")}, Unheard},
		{"a route kept as another machine at endpoints it no longer has", "h", []Meeting{answered("h2", b), failed(c)}, []CachedMachine{keptAs("h3", c, "old")}, Unheard},
		{"every route answered with another id", "h", []Meeting{answered("h2", b), answered("h3", c)}, nil, Absent},
		{"a route gave no answer and is kept as another machine", "h", []Meeting{answered("h2", b), failed(c)}, []CachedMachine{keptAs("h3", c, "ec")}, Absent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := locate(tc.q, tc.meetings, tc.cached, []Entry{b, c})
			if got.Place != tc.want {
				t.Fatalf("%v, want %v", got.Place, tc.want)
			}
			if got.Place == Found && !hasRoute(got.Machine.Routes, "b") {
				t.Fatalf("found %+v, want the machine at b", got.Machine)
			}
		})
	}
	if got := locate("h", nil, nil, nil); got.Place != Absent {
		t.Fatalf("with nothing listed: %v, want Absent", got.Place)
	}
}
