package remote

import (
	"context"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

func TestNamesFollowARenamedLabel(t *testing.T) {
	listing := []ListedHost{{Label: "mac-one", Endpoints: []string{"a"}}}
	ids := map[string]backend.ServerID{"": id("h-me", "i0"), "mac-one": id("h-b", "i1")}
	r := newRig(nil, listing, ids)
	if got := r.dir.Names(context.Background(), []string{"h-b", "h-unknown"}); !reflect.DeepEqual(got, map[string]string{"h-b": "mac-one"}) {
		t.Fatalf("%v", got)
	}
	r.fake.Listing = []ListedHost{{Label: "studio", Endpoints: []string{"a"}}}
	r.fake.IDs["studio"] = ids["mac-one"]
	if got := r.dir.Names(context.Background(), []string{"h-b"}); !reflect.DeepEqual(got, map[string]string{"h-b": "studio"}) {
		t.Fatalf("%v", got)
	}
}

func TestNamesReadTheHostListOnceForEveryID(t *testing.T) {
	listing := []ListedHost{{Label: "b", Endpoints: []string{"eb"}}, {Label: "c", Endpoints: []string{"ec"}}}
	r := newRig(nil, listing, map[string]backend.ServerID{"": id("h-me", "i0"), "b": id("h-b", "i1"), "c": id("h-c", "i2")})
	r.dir.Meet(context.Background(), mustEntries(t, r.dir), ListedAs(mustEntries(t, r.dir)))
	before := r.fake.LabelsCalls()
	got := r.dir.Names(context.Background(), []string{"h-b", "h-c"})
	if !reflect.DeepEqual(got, map[string]string{"h-b": "b", "h-c": "c"}) || r.fake.LabelsCalls()-before != 1 {
		t.Fatalf("%v, %d host list reads", got, r.fake.LabelsCalls()-before)
	}
}
