//go:build unix

package file_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

func TestRoutesAreKeptBetweenProcesses(t *testing.T) {
	dir := t.TempDir()
	want := []remote.CachedMachine{{ID: "h", Routes: []remote.CachedRoute{{Route: "mac", Endpoints: []string{"e"}, Down: true}}}}
	if got, err := open(t, dir, roomy(), clock.Real{}).Routes().Load(ctx); err != nil || len(got) != 0 {
		t.Fatalf("a new state dir knows %+v, %v", got, err)
	}
	if err := open(t, dir, roomy(), clock.Real{}).Routes().Save(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := open(t, dir, roomy(), clock.Real{}).Routes().Load(ctx)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestRoutesFromANewerFormatAreRefused(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	if err := os.WriteFile(filepath.Join(dir, "machines.json"), []byte(`{"version":99,"machines":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Routes().Load(ctx); err == nil {
		t.Fatal("a file written by a newer rex-agents was read")
	}
}
