package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

func TestParseStartLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		dash int
		want StartLine
		err  string
	}{
		{"harness alone", []string{"claude"}, -1, StartLine{"claude", ConfiguredFlags{}}, ""},
		{"flags after --", []string{"claude", "--model", "x"}, 1, StartLine{"claude", GivenFlags{"--model", "x"}}, ""},
		{"-- and nothing after", []string{"claude"}, 1, StartLine{"claude", GivenFlags{}}, ""},
		{"no harness", nil, -1, StartLine{}, "takes one HARNESS"},
		{"two harnesses", []string{"claude", "omp"}, -1, StartLine{}, "takes one HARNESS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseStartLine(tc.args, tc.dash)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%+v %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestRouteStart(t *testing.T) {
	mac := remote.Machine{Name: "mac"}
	for _, tc := range []struct {
		name    string
		host    remote.Machine
		session string
		lend    LendFlag
		listed  bool
		labels  func() ([]string, error)
		want    StartRoute
		err     string
	}{
		{"here", remote.Machine{Self: true}, "", LendUnset, false, nil, StartHere, ""},
		{"here, session given", remote.Machine{Self: true}, "s", LendUnset, false, nil, StartHere, ""},
		{"lending needs another machine", remote.Machine{Self: true}, "", LendOn, false, nil, StartHere, "--forward-ssh-agent needs --host, another machine"},
		{"another machine needs a session: its labels", mac, "", LendUnset, false, func() ([]string, error) { return []string{"agents", "work"}, nil }, StartHere,
			"start-agent on another machine needs --session, a session on mac; its sessions are: agents, work"},
		{"another machine needs a session: it has none", mac, "", LendUnset, false, func() ([]string, error) { return nil, nil }, StartHere,
			"start-agent on another machine needs --session, a session on mac; it has no sessions"},
		{"another machine needs a session: no labels to give", mac, "", LendUnset, false, func() ([]string, error) { return nil, errors.New("unreachable") }, StartHere,
			"start-agent on another machine needs --session, a session on mac"},
		{"forwarded", mac, "s", LendUnset, false, nil, StartForward, ""},
		{"lent, host listed", mac, "s", LendUnset, true, nil, StartLend, ""},
		{"lent, by the flag", mac, "s", LendOn, false, nil, StartLend, ""},
		{"not lent, flag off for a listed host", mac, "s", LendOff, true, nil, StartForward, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RouteStart(tc.host, tc.session, tc.lend, func() bool { return tc.listed }, tc.labels)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("err %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("%v %v, want %v", got, err, tc.want)
			}
		})
	}
}
