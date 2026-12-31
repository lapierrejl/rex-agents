//go:build unix

package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/config"
)

func TestInstallMakesTheStateDirOwnerOnly(t *testing.T) {
	state := filepath.Join(t.TempDir(), "state")
	s := installEnv(&unitMgr{}, bothOnPath)
	s.Config = func() (config.Config, error) {
		c := config.Defaults()
		c.Paths.StateDir = state
		return c, nil
	}
	s.MkdirAll = os.MkdirAll
	if _, err := s.Install(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(state)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("%s is %v", state, fi.Mode())
	}
}
