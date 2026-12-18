// Package paths is the one place that knows where rex-agents keeps files: the
// XDG layout on both OSes, with no spaces in the paths.
package paths

import (
	"errors"
	"path/filepath"
	"strings"
)

const dirName = "rex-agents"

// Getenv reads one environment variable; "" means unset.
type Getenv func(key string) string

func xdg(getenv Getenv, key string, homeRel ...string) (string, error) {
	if v := getenv(key); filepath.IsAbs(v) {
		return filepath.Join(v, dirName), nil
	}
	home := getenv("HOME")
	if !filepath.IsAbs(home) {
		return "", errors.New("paths: " + key + " is unset and HOME is not an absolute path")
	}
	return filepath.Join(append([]string{home}, append(homeRel, dirName)...)...), nil
}

// StateDir is override when set, with a leading ~ as the home directory, else
// $XDG_STATE_HOME/rex-agents.
func StateDir(getenv Getenv, override string) (string, error) {
	if override != "" {
		home := getenv("HOME")
		p := ExpandHome(override, home)
		if p != override && !filepath.IsAbs(home) {
			return "", errors.New("paths: state_dir " + override + " starts with ~ and HOME is not an absolute path")
		}
		return p, nil
	}
	return xdg(getenv, "XDG_STATE_HOME", ".local", "state")
}

// ConfigFile is $XDG_CONFIG_HOME/rex-agents/config.toml.
func ConfigFile(getenv Getenv) (string, error) {
	dir, err := xdg(getenv, "XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.toml"), nil
}

// ExpandHome replaces a leading "~/" in p with home; any other path is as given.
func ExpandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return p
}
