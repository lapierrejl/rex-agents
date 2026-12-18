package app

import (
	"context"
	"reflect"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/config"
)

type menuFile struct{ env map[string]string }

func (f *menuFile) Install(_ context.Context, _, _ string, env map[string]string) (string, error) {
	f.env = env
	return "", nil
}

func TestMenusInstallSavesTheSettingsOfItsEnvironment(t *testing.T) {
	f := &menuFile{}
	found := func(name string) (string, error) { return "/bin/" + name, nil }
	m := Menus{Config: config.Defaults(), File: f, LookPath: found, Environ: func() []string {
		return []string{"REX_AGENTS_HOST_NAME=desk", "XDG_CONFIG_HOME=/c", "XDG_STATE_HOME=/s", "HOME=/h", "REX_BLOCK=block:x"}
	}}
	if _, err := m.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"REX_AGENTS_HOST_NAME": "desk", "XDG_CONFIG_HOME": "/c", "XDG_STATE_HOME": "/s"}
	if !reflect.DeepEqual(f.env, want) {
		t.Fatalf("%q", f.env)
	}
}
