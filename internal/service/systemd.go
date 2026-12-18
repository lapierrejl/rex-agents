package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// systemd manages a user unit named after the label's last element.
type systemd struct {
	name, dir string
	// linked is set when dir is not systemd's own user directory: systemd
	// then finds the unit only through `systemctl link`.
	linked bool
	run    Runner
}

func newSystemd(s Spec, home string, run Runner) *systemd {
	own := filepath.Join(home, ".config", "systemd", "user")
	name := s.Label
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	return &systemd{name: name + ".service", dir: s.Dir, linked: filepath.Clean(s.Dir) != own, run: run}
}

func (s *systemd) UnitPath() string { return filepath.Join(s.dir, s.name) }

func (s *systemd) ctl(ctx context.Context, args ...string) ([]byte, error) {
	return s.run.Run(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

// states are the words systemctl prints for is-active and is-enabled. Both
// exit non-zero for inactive and disabled, so the word, not the exit status,
// is the answer; anything else (no user bus, say) is a failed query.
var (
	activeStates  = []string{"active", "inactive", "failed", "activating", "deactivating", "reloading", "maintenance"}
	enabledStates = []string{"enabled", "enabled-runtime", "linked", "linked-runtime", "alias", "masked", "masked-runtime",
		"static", "indirect", "disabled", "generated", "transient", "bad", "not-found"}
)

// query runs is-active or is-enabled and returns the state word.
func (s *systemd) query(ctx context.Context, verb string, known []string) (string, error) {
	out, err := s.ctl(ctx, verb, s.name)
	word := strings.TrimSpace(string(out))
	for _, k := range known {
		if word == k {
			return word, nil
		}
	}
	if err == nil {
		return word, nil
	}
	return "", fmt.Errorf("systemctl --user %s %s: %w", verb, s.name, err)
}

// Install writes the unit without enabling or starting it, and disables one
// an earlier install enabled: the service starts on demand, not at login. A
// running service whose unit changed is restarted onto it. If a step fails the
// previous file is put back, so the retry sees a unit that differs from what
// is loaded and applies it again instead of finding identical contents.
func (s *systemd) Install(ctx context.Context, u Unit) (err error) {
	data := renderUnit(u)
	old, err := readIfExists(s.UnitPath())
	if err != nil {
		return err
	}
	enabled, err := s.query(ctx, "is-enabled", enabledStates)
	if err != nil {
		return err
	}
	changed := !sameBytes(old, data)
	if !changed && enabled != "enabled" {
		return nil
	}
	running, err := s.running(ctx)
	if err != nil {
		return err
	}
	if err := WriteFile(s.UnitPath(), data); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		if old == nil {
			err = errors.Join(err, removeIfExists(s.UnitPath()))
		} else {
			err = errors.Join(err, WriteFile(s.UnitPath(), old))
		}
		_, _ = s.ctl(ctx, "daemon-reload")
	}()
	// disable before link: disabling a linked unit unlinks it.
	if enabled == "enabled" {
		if _, err := s.ctl(ctx, "disable", s.name); err != nil {
			return err
		}
	}
	if s.linked {
		if _, err := s.ctl(ctx, "link", s.UnitPath()); err != nil {
			return err
		}
	}
	if _, err := s.ctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	// Disabling does not touch a running process: only a changed unit needs one.
	if !running || !changed {
		return nil
	}
	_, err = s.ctl(ctx, "restart", s.name)
	return err
}

// running is whether the unit is active or on its way up.
func (s *systemd) running(ctx context.Context) (bool, error) {
	active, err := s.query(ctx, "is-active", activeStates)
	return active == "active" || active == "activating" || active == "reloading", err
}

func (s *systemd) State(ctx context.Context) (State, error) {
	if ok, err := exists(s.UnitPath()); err != nil || !ok {
		return NotInstalled, err
	}
	if up, err := s.running(ctx); err != nil || !up {
		return Stopped, err
	}
	return Running, nil
}

func (s *systemd) Start(ctx context.Context) error {
	if ok, err := exists(s.UnitPath()); err != nil || !ok {
		return orNotInstalled(err)
	}
	_, err := s.ctl(ctx, "start", s.name)
	return err
}

func (s *systemd) Stop(ctx context.Context) error {
	if ok, err := exists(s.UnitPath()); err != nil || !ok {
		return orNotInstalled(err)
	}
	_, err := s.ctl(ctx, "stop", s.name)
	return err
}

func (s *systemd) Restart(ctx context.Context) (bool, error) {
	st, err := s.State(ctx)
	if err != nil {
		return false, err
	}
	switch st {
	case NotInstalled:
		return false, ErrNotInstalled
	case Stopped:
		return false, nil
	}
	_, err = s.ctl(ctx, "restart", s.name)
	return err == nil, err
}

func (s *systemd) Uninstall(ctx context.Context) error {
	ok, err := exists(s.UnitPath())
	if err != nil || !ok {
		return err
	}
	if _, err := s.ctl(ctx, "disable", "--now", s.name); err != nil {
		return err
	}
	if err := removeIfExists(s.UnitPath()); err != nil {
		return err
	}
	_, err = s.ctl(ctx, "daemon-reload")
	return err
}

func (s *systemd) Status(ctx context.Context) (string, error) {
	if ok, err := exists(s.UnitPath()); err != nil || !ok {
		return "not installed", orNotInstalled(err)
	}
	active, err := s.query(ctx, "is-active", activeStates)
	if err != nil {
		return "", err
	}
	enabled, err := s.query(ctx, "is-enabled", enabledStates)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s, %s: %s", active, enabled, s.UnitPath()), nil
}

// unitQuote quotes one ExecStart word: systemd splits on whitespace, honours
// double quotes and backslash escapes, and expands % and $ specifiers.
func unitQuote(w string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`, "\n", `\n`, "\r", `\r`)
	return `"` + r.Replace(w) + `"`
}

// renderUnit is the user unit: after the Rex server, restarted on any exit.
func renderUnit(u Unit) []byte {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=rex-agents watcher\n")
	if len(u.After) > 0 {
		fmt.Fprintf(&b, "After=%s\n", strings.Join(u.After, " "))
	}
	if len(u.Wants) > 0 {
		fmt.Fprintf(&b, "Wants=%s\n", strings.Join(u.Wants, " "))
	}
	fmt.Fprintf(&b, "StartLimitIntervalSec=%d\n\n[Service]\n", int(u.StartLimitInterval/time.Second))
	words := make([]string, 0, len(u.Args)+1)
	for _, w := range append([]string{u.Program}, u.Args...) {
		words = append(words, unitQuote(w))
	}
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(words, " "))
	for _, k := range slices.Sorted(maps.Keys(u.Env)) {
		fmt.Fprintf(&b, "Environment=%s\n", unitQuote(k+"="+u.Env[k]))
	}
	fmt.Fprintf(&b, "Restart=always\nRestartSec=%d\nTimeoutStopSec=%d\n\n[Install]\nWantedBy=default.target\n", seconds(u.RestartDelay), seconds(u.StopTimeout))
	return []byte(b.String())
}
