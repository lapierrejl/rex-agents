package paths

import "testing"

func env(m map[string]string) Getenv { return func(k string) string { return m[k] } }

func TestStateDir(t *testing.T) {
	cases := []struct {
		name     string
		env      map[string]string
		override string
		want     string
		wantErr  bool
	}{
		{"xdg set", map[string]string{"XDG_STATE_HOME": "/x/state", "HOME": "/h"}, "", "/x/state/rex-agents", false},
		{"xdg unset", map[string]string{"HOME": "/h"}, "", "/h/.local/state/rex-agents", false},
		{"relative xdg ignored", map[string]string{"XDG_STATE_HOME": "rel", "HOME": "/h"}, "", "/h/.local/state/rex-agents", false},
		{"override wins", map[string]string{"HOME": "/h"}, "/custom", "/custom", false},
		{"override under home", map[string]string{"HOME": "/h"}, "~/s", "/h/s", false},
		{"override under home with no home", map[string]string{}, "~/s", "", true},
		{"no home", map[string]string{}, "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := StateDir(env(c.env), c.override)
			if (err != nil) != c.wantErr || got != c.want {
				t.Fatalf("got %q, %v; want %q, err=%v", got, err, c.want, c.wantErr)
			}
		})
	}
}

func TestConfigFile(t *testing.T) {
	got, err := ConfigFile(env(map[string]string{"HOME": "/h"}))
	if err != nil || got != "/h/.config/rex-agents/config.toml" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestExpandHome(t *testing.T) {
	for in, want := range map[string]string{"~": "/h", "~/a b/c": "/h/a b/c", "/abs": "/abs", "~x/y": "~x/y", "rel": "rel"} {
		if got := ExpandHome(in, "/h"); got != want {
			t.Errorf("ExpandHome(%q) = %q, want %q", in, got, want)
		}
	}
}
