package core

import (
	"slices"
	"testing"
)

type item struct{ id, host string }

func rename(items []item, names func([]string) map[string]string) []item {
	return Renamed(items, func(it item) string { return it.id },
		func(it item, n string) item { it.host = n; return it }, names)
}

func TestRenamedAsksOnceForEachIDAndKeepsWhatItCannotName(t *testing.T) {
	var asked [][]string
	names := func(ids []string) map[string]string {
		asked = append(asked, ids)
		return map[string]string{"h-b": "studio"}
	}
	got := rename([]item{{"h-b", "old"}, {"", "here"}, {"h-c", "gone"}, {"h-b", "old"}}, names)
	want := []item{{"h-b", "studio"}, {"", "here"}, {"h-c", "gone"}, {"h-b", "studio"}}
	if !slices.Equal(got, want) || len(asked) != 1 || !slices.Equal(asked[0], []string{"h-b", "h-c"}) {
		t.Fatalf("got %v, asked %v", got, asked)
	}
}

func TestRenamedDoesNotAskWhenNoItemHasAnID(t *testing.T) {
	got := rename([]item{{"", "here"}}, func([]string) map[string]string {
		t.Fatal("asked")
		return nil
	})
	if !slices.Equal(got, []item{{"", "here"}}) {
		t.Fatalf("%v", got)
	}
}
