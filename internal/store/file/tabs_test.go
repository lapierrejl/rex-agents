//go:build unix

package file_test

import (
	"fmt"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/clock"
)

func TestTabsKeepTheLastIDPerSessionAndLabel(t *testing.T) {
	dir := t.TempDir()
	set := func(session, label, id string) {
		t.Helper()
		if err := open(t, dir, roomy(), clock.Real{}).Tabs().SetTab(ctx, session, label, id); err != nil {
			t.Fatal(err)
		}
	}
	want := func(session, label, id string) {
		t.Helper()
		if got, err := open(t, dir, roomy(), clock.Real{}).Tabs().Tab(ctx, session, label); err != nil || got != id {
			t.Errorf("Tab(%s, %s) = %q, %v, want %q", session, label, got, err, id)
		}
	}
	want("s1", "agents", "")
	set("s1", "agents", "w1")
	set("s2", "agents", "w2")
	set("s1", "other", "w3")
	set("s1", "agents", "w4")
	want("s1", "agents", "w4")
	want("s2", "agents", "w2")
	want("s1", "other", "w3")

	for i := range 198 {
		set(fmt.Sprintf("later%d", i), "agents", "w")
	}
	want("s2", "agents", "")
	want("s1", "agents", "w4")
}
