package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"howett.net/plist"
)

type call struct{ name, args string }

// exitErr is a tool that ran and exited with a status.
type exitErr int

func (e exitErr) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitErr) ExitCode() int { return int(e) }

func has(t *testing.T, p string) bool {
	t.Helper()
	ok, err := exists(p)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// fakeRun records calls and fails the ones whose "name args" is in fail (exit
// status 1, with any out), in failOnce (the first time only), or in code (that
// exit status).
type fakeRun struct {
	failOnce map[string]bool
	code     map[string]int
	// gone makes `launchctl print` fail once a bootout has run; stuck keeps
	// gone makes `launchctl print` fail once a bootout has run; stuck keeps
	// the job loaded whatever is done to it.
	gone, stuck bool
	calls       []call
	fail        map[string]bool
	out         map[string]string
}

func (f *fakeRun) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	c := call{name, strings.Join(args, " ")}
	f.calls = append(f.calls, c)
	key := c.name + " " + c.args
	if strings.HasPrefix(c.args, "bootout") {
		f.gone = true
	}
	if f.gone && !f.stuck && strings.HasPrefix(c.args, "print") {
		return nil, exitErr(notFoundExit)
	}
	if f.failOnce[key] {
		delete(f.failOnce, key)
		return []byte(f.out[key]), exitErr(1)
	}
	if n, ok := f.code[key]; ok {
		return []byte(f.out[key]), exitErr(n)
	}
	if f.fail[key] {
		return []byte(f.out[key]), exitErr(1)
	}
	return []byte(f.out[key]), nil
}

func (f *fakeRun) log() string {
	var s []string
	for _, c := range f.calls {
		s = append(s, c.name+" "+c.args)
	}
	return strings.Join(s, "\n")
}

var unit = Unit{
	Program:     "/Users/me/Library/Application Support/shim/rex-agents",
	Args:        []string{"watch"},
	Env:         map[string]string{"REX_AGENTS_REX_BINARY": "/opt/Rex App/rex", "A": `q"%$`},
	StopTimeout: 10*time.Second + time.Millisecond,
	LogPath:     "/state/watch.log",
	After:       []string{"rex.service", "rex.socket"}, Wants: []string{"rex.service"},
	RestartDelay: 3 * time.Second, StartLimitInterval: 0,
}

var launchdSpec = func(dir string) Spec {
	return Spec{Label: "com.x.y", Dir: dir, UnloadTimeout: time.Second, Poll: 250 * time.Millisecond}
}

func TestPlist(t *testing.T) {
	raw, err := renderPlist("com.x.y", unit)
	if err != nil {
		t.Fatal(err)
	}
	var got agentPlist
	if _, err := plist.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := agentPlist{
		Label:            "com.x.y",
		ProgramArguments: []string{"/Users/me/Library/Application Support/shim/rex-agents", "watch"},
		Environment:      unit.Env,
		RunAtLoad:        true, KeepAlive: true,
		ExitTimeOut: 11, // rounded up: never below the configured stop
		StdoutPath:  "/state/watch.log", StderrPath: "/state/watch.log",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestUnit(t *testing.T) {
	got := string(renderUnit(unit))
	for _, want := range []string{
		"After=rex.service rex.socket", "Wants=rex.service", "Restart=always", "RestartSec=3", "StartLimitIntervalSec=0", "TimeoutStopSec=11",
		`ExecStart="/Users/me/Library/Application Support/shim/rex-agents" "watch"`,
		`Environment="A=q\"%%$$"`, `Environment="REX_AGENTS_REX_BINARY=/opt/Rex App/rex"`,
		"WantedBy=default.target",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit lacks %q:\n%s", want, got)
		}
	}
}

func TestStopTimeoutNeverBelowOneSecond(t *testing.T) {
	if seconds(0) != 1 || seconds(time.Second) != 1 || seconds(1001*time.Millisecond) != 2 {
		t.Fatal("seconds rounds wrongly")
	}
}

func TestLaunchdInstallFresh(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{code: map[string]int{"launchctl print gui/501/com.x.y": notFoundExit}}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "com.x.y.plist")); err != nil {
		t.Fatal(err)
	}
	if run.log() != "launchctl print gui/501/com.x.y" {
		t.Fatalf("install must load nothing:\n%s", run.log())
	}
}

func TestLaunchdInstallUnchangedIsNoop(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	raw, _ := renderPlist("com.x.y", unit)
	_ = os.WriteFile(l.UnitPath(), raw, 0o644)
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if run.log() != "" {
		t.Fatalf("an unchanged unit was touched:\n%s", run.log())
	}
}

func TestLaunchdInstallChangedReloads(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	_ = os.WriteFile(l.UnitPath(), []byte("old"), 0o644)
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run.log(), "bootout gui/501/com.x.y\nlaunchctl print gui/501/com.x.y\nlaunchctl bootstrap") {
		t.Fatalf("calls:\n%s", run.log())
	}
}

func TestLaunchdInstallOfAStoppedJobStaysStopped(t *testing.T) {
	run := &fakeRun{code: map[string]int{"launchctl print gui/501/com.x.y": notFoundExit}}
	l := newLaunchd(launchdSpec(t.TempDir()), "/home", 501, run)
	_ = os.WriteFile(l.UnitPath(), []byte("old"), 0o644)
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(run.log(), "bootstrap") || strings.Contains(run.log(), "bootout") {
		t.Fatalf("a stopped job was loaded:\n%s", run.log())
	}
	raw, _ := renderPlist("com.x.y", unit)
	if got, _ := os.ReadFile(l.UnitPath()); string(got) != string(raw) {
		t.Fatal("plist not rewritten")
	}
}

func legacyPlist(t *testing.T, home string) string {
	t.Helper()
	p := filepath.Join(home, "Library", "LaunchAgents", "com.x.y.plist")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLaunchdInstallMovesALoadedLegacyJobAndKeepsItRunning(t *testing.T) {
	home := t.TempDir()
	legacy := legacyPlist(t, home)
	run := &fakeRun{}
	l := newLaunchd(launchdSpec(t.TempDir()), home, 501, run)
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if has(t, legacy) {
		t.Fatal("the plist launchd loads at login is still there")
	}
	log := run.log()
	if i, j := strings.Index(log, "bootout"), strings.Index(log, "bootstrap gui/501 "+l.UnitPath()); i < 0 || j < i {
		t.Fatalf("want bootout, then bootstrap from the new path:\n%s", log)
	}
}

func TestLaunchdInstallRemovesAnUnloadedLegacyPlistWithoutLoadingAnything(t *testing.T) {
	home := t.TempDir()
	legacy := legacyPlist(t, home)
	run := &fakeRun{code: map[string]int{"launchctl print gui/501/com.x.y": notFoundExit}}
	l := newLaunchd(launchdSpec(t.TempDir()), home, 501, run)
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if has(t, legacy) || strings.Contains(run.log(), "bootstrap") || strings.Contains(run.log(), "bootout") {
		t.Fatalf("legacy present %v\n%s", has(t, legacy), run.log())
	}
}

func TestLaunchdUninstallRemovesTheLegacyPlistToo(t *testing.T) {
	home := t.TempDir()
	legacy := legacyPlist(t, home)
	run := &fakeRun{code: map[string]int{"launchctl print gui/501/com.x.y": notFoundExit}}
	l := newLaunchd(launchdSpec(t.TempDir()), home, 501, run)
	if err := l.Uninstall(context.Background()); err != nil || has(t, legacy) {
		t.Fatalf("%v legacy present %v", err, has(t, legacy))
	}
}

func TestLaunchdInUnitDirOfLegacyIsNotMigrated(t *testing.T) {
	home := t.TempDir()
	legacy := legacyPlist(t, home)
	run := &fakeRun{code: map[string]int{"launchctl print gui/501/com.x.y": notFoundExit}}
	l := newLaunchd(launchdSpec(filepath.Dir(legacy)), home, 501, run)
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	raw, _ := renderPlist("com.x.y", unit)
	if got, _ := os.ReadFile(legacy); string(got) != string(raw) {
		t.Fatal("the configured unit was removed or not written")
	}
}

func TestLaunchdStartStopState(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	ctx := context.Background()
	if err := l.Start(ctx); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("%v", err)
	}
	if err := l.Stop(ctx); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("%v", err)
	}
	_ = os.WriteFile(l.UnitPath(), []byte("x"), 0o644)
	run.code = map[string]int{"launchctl print gui/501/com.x.y": notFoundExit}
	if st, err := l.State(ctx); err != nil || st != Stopped {
		t.Fatalf("%v %v", st, err)
	}
	if err := l.Start(ctx); err != nil || !strings.HasSuffix(run.log(), "launchctl bootstrap gui/501 "+dir+"/com.x.y.plist") {
		t.Fatalf("%v\n%s", err, run.log())
	}
	run.code, run.calls = nil, nil
	run.out = map[string]string{"launchctl print gui/501/com.x.y": "\tpid = 7\n"}
	if st, _ := l.State(ctx); st != Running {
		t.Fatalf("state %v", st)
	}
	run.calls = nil
	if err := l.Start(ctx); err != nil || run.log() != "launchctl print gui/501/com.x.y" {
		t.Fatalf("starting a running job:\n%s", run.log())
	}
	run.out = map[string]string{"launchctl print gui/501/com.x.y": "state = waiting\n"}
	run.calls = nil
	if err := l.Start(ctx); err != nil || !strings.HasSuffix(run.log(), "launchctl kickstart gui/501/com.x.y") {
		t.Fatalf("%v\n%s", err, run.log())
	}
	run.calls = nil
	if err := l.Stop(ctx); err != nil || !strings.Contains(run.log(), "launchctl bootout gui/501/com.x.y") {
		t.Fatalf("%v\n%s", err, run.log())
	}
}

func TestLaunchdUninstallAndStatus(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{out: map[string]string{"launchctl print gui/501/com.x.y": "state = running\n\tpid = 4242\n"}}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	if s, err := l.Status(context.Background()); !errors.Is(err, ErrNotInstalled) || s != "not installed" {
		t.Fatalf("status before install: %q %v", s, err)
	}
	if err := l.Uninstall(context.Background()); err != nil {
		t.Fatalf("uninstalling what is not installed: %v", err)
	}
	run.gone = false
	_ = os.WriteFile(l.UnitPath(), []byte("x"), 0o644)
	if s, err := l.Status(context.Background()); err != nil || !strings.Contains(s, "pid 4242") {
		t.Fatalf("status: %q %v", s, err)
	}
	if err := l.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if has(t, l.UnitPath()) || !strings.Contains(run.log(), "bootout gui/501/com.x.y") {
		t.Fatalf("not removed:\n%s", run.log())
	}
}

func TestSystemdName(t *testing.T) {
	s := newSystemd(Spec{Label: "com.lapierrejl.rex-agents", Dir: "/home/u/.config/systemd/user"}, "/home/u", &fakeRun{})
	if s.UnitPath() != "/home/u/.config/systemd/user/rex-agents.service" {
		t.Fatal(s.UnitPath())
	}
}

func TestSystemdInstall(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	if err := s.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	want := "systemctl --user is-enabled rex-agents.service\nsystemctl --user is-active rex-agents.service\nsystemctl --user link " + dir + "/rex-agents.service\nsystemctl --user daemon-reload"
	if run.log() != want {
		t.Fatalf("calls:\n%s", run.log())
	}
}

func TestSystemdInstallDisablesAnEnabledUnitWithoutRestartingIt(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{out: map[string]string{
		"systemctl --user is-enabled rex-agents.service": "enabled\n", "systemctl --user is-active rex-agents.service": "active\n"}}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	_ = os.WriteFile(s.UnitPath(), renderUnit(unit), 0o644)
	if err := s.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	log := run.log()
	i, j := strings.Index(log, "disable rex-agents"), strings.Index(log, "link ")
	if i < 0 || j < i || strings.Contains(log, "restart") {
		t.Fatalf("want disable, then link, and no restart of an unchanged unit:\n%s", log)
	}
}

func TestSystemdInstallNeverEnablesOrStartsAStoppedUnit(t *testing.T) {
	run := &fakeRun{out: map[string]string{
		"systemctl --user is-enabled rex-agents.service": "disabled\n", "systemctl --user is-active rex-agents.service": "inactive\n"}}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: t.TempDir()}, "/h", run)
	_ = os.WriteFile(s.UnitPath(), []byte("old"), 0o644)
	if err := s.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"enable", "start", "restart"} {
		if strings.Contains(run.log(), " "+bad+" ") {
			t.Fatalf("ran %s:\n%s", bad, run.log())
		}
	}
}

func TestSystemdStartStopState(t *testing.T) {
	run := &fakeRun{out: map[string]string{"systemctl --user is-active rex-agents.service": "inactive\n"}}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: t.TempDir()}, "/h", run)
	ctx := context.Background()
	if err := s.Start(ctx); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("%v", err)
	}
	_ = os.WriteFile(s.UnitPath(), []byte("x"), 0o644)
	if st, err := s.State(ctx); err != nil || st != Stopped {
		t.Fatalf("%v %v", st, err)
	}
	if did, err := s.Restart(ctx); err != nil || did || strings.Contains(run.log(), "restart") {
		t.Fatalf("a stopped unit was restarted: %v\n%s", err, run.log())
	}
	if err := s.Start(ctx); err != nil || !strings.HasSuffix(run.log(), "systemctl --user start rex-agents.service") {
		t.Fatalf("%v\n%s", err, run.log())
	}
	if err := s.Stop(ctx); err != nil || !strings.HasSuffix(run.log(), "systemctl --user stop rex-agents.service") {
		t.Fatalf("%v\n%s", err, run.log())
	}
}

func TestSystemdInstallUnchangedIsNoop(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{out: map[string]string{
		"systemctl --user is-enabled rex-agents.service": "disabled\n", "systemctl --user is-active rex-agents.service": "active\n"}}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	_ = os.WriteFile(s.UnitPath(), renderUnit(unit), 0o644)
	if err := s.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(run.log(), "restart") || strings.Contains(run.log(), "daemon-reload") || strings.Contains(run.log(), "disable") {
		t.Fatalf("calls:\n%s", run.log())
	}
}

func TestSystemdUninstallAndStatus(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{out: map[string]string{
		"systemctl --user is-active rex-agents.service": "active\n", "systemctl --user is-enabled rex-agents.service": "enabled\n"}}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	if err := s.Uninstall(context.Background()); err != nil {
		t.Fatalf("uninstalling what is not installed: %v", err)
	}
	_ = os.WriteFile(s.UnitPath(), []byte("x"), 0o644)
	if st, err := s.Status(context.Background()); err != nil || !strings.HasPrefix(st, "active, enabled") {
		t.Fatalf("%q %v", st, err)
	}
	if err := s.Uninstall(context.Background()); err != nil || has(t, s.UnitPath()) {
		t.Fatalf("not removed: %v", err)
	}
	if !strings.Contains(run.log(), "disable --now rex-agents.service") {
		t.Fatal(run.log())
	}
}

func TestSystemdOwnDirIsNotLinked(t *testing.T) {
	home := t.TempDir()
	run := &fakeRun{}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: filepath.Join(home, ".config", "systemd", "user")}, home, run)
	if err := s.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(run.log(), "link") || strings.Contains(run.log(), " enable ") {
		t.Fatalf("calls:\n%s", run.log())
	}
}

func TestSystemdUninstallOfNothingRunsNothing(t *testing.T) {
	run := &fakeRun{}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: t.TempDir()}, "/h", run)
	if err := s.Uninstall(context.Background()); err != nil || len(run.calls) != 0 {
		t.Fatalf("%v\n%s", err, run.log())
	}
}

func TestSystemdRestart(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	if _, err := s.Restart(context.Background()); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("%v", err)
	}
	_ = os.WriteFile(s.UnitPath(), []byte("x"), 0o644)
	run.out = map[string]string{"systemctl --user is-active rex-agents.service": "active\n"}
	if did, err := s.Restart(context.Background()); err != nil || !did || !strings.HasSuffix(run.log(), "systemctl --user restart rex-agents.service") {
		t.Fatalf("%v\n%s", err, run.log())
	}
}

func TestLaunchdRestart(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	if _, err := l.Restart(context.Background()); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("%v", err)
	}
	_ = os.WriteFile(l.UnitPath(), []byte("x"), 0o644)
	run.out = map[string]string{"launchctl print gui/501/com.x.y": "state = waiting\n"}
	if did, err := l.Restart(context.Background()); err != nil || did || strings.Contains(run.log(), "kickstart") {
		t.Fatalf("a stopped job was restarted: %v\n%s", err, run.log())
	}
	run.out = map[string]string{"launchctl print gui/501/com.x.y": "\tpid = 7\n"}
	run.calls = nil
	if did, err := l.Restart(context.Background()); err != nil || !did || !strings.HasSuffix(run.log(), "launchctl kickstart -k gui/501/com.x.y") {
		t.Fatalf("%v\n%s", err, run.log())
	}
}

func TestLaunchdWaitsForTheJobToLeaveBeforeBootstrap(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	_ = os.WriteFile(l.UnitPath(), []byte("old"), 0o644)
	slept := 0
	l.sleep = func(time.Duration) {
		slept++
		if slept == 2 {
			run.stuck = false
			run.gone = true
		}
	}
	run.stuck = true
	if err := l.Install(context.Background(), unit); err != nil {
		t.Fatal(err)
	}
	if slept != 2 || !strings.HasSuffix(run.log(), "com.x.y.plist") {
		t.Fatalf("slept %d\n%s", slept, run.log())
	}
}

func TestLaunchdGivesUpWhenTheJobStays(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{stuck: true}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	l.sleep = func(time.Duration) {}
	_ = os.WriteFile(l.UnitPath(), []byte("old"), 0o644)
	if err := l.Install(context.Background(), unit); err == nil || strings.Contains(run.log(), "bootstrap") {
		t.Fatalf("%v\n%s", err, run.log())
	}
}

func TestUnitQuoteEscapesDollarAndNewline(t *testing.T) {
	if got, want := unitQuote("a$b\nc\r"), `"a$$b\nc\r"`; got != want {
		t.Fatalf("%s != %s", got, want)
	}
}

func TestRotateLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "watch.log")
	if err := RotateLog(p, 4); err != nil {
		t.Fatalf("missing log: %v", err)
	}
	_ = os.WriteFile(p, []byte("1234"), 0o644)
	_ = RotateLog(p, 4)
	if !has(t, p) {
		t.Fatal("a log at the cap was moved")
	}
	_ = os.WriteFile(p, []byte("12345"), 0o644)
	if err := RotateLog(p, 4); err != nil || has(t, p) || !has(t, p+".1") {
		t.Fatalf("not rotated: %v", err)
	}
}

const (
	lPrint     = "launchctl print gui/501/com.x.y"
	lBootout   = "launchctl bootout gui/501/com.x.y"
	sRestart   = "systemctl --user restart rex-agents.service"
	sIsEnabled = "systemctl --user is-enabled rex-agents.service"
	sIsActive  = "systemctl --user is-active rex-agents.service"
)

func TestLaunchdAFailedQueryIsNotAnAbsentJob(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{code: map[string]int{lPrint: 1}, out: map[string]string{lPrint: "Bad request."}}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	_ = os.WriteFile(l.UnitPath(), []byte("x"), 0o644)
	ctx := context.Background()
	if err := l.Uninstall(ctx); err == nil || !has(t, l.UnitPath()) {
		t.Fatalf("uninstall removed the plist after a failed query: %v", err)
	}
	if err := l.Install(ctx, unit); err == nil || strings.Contains(run.log(), "bootstrap") {
		t.Fatalf("install went on after a failed query: %v\n%s", err, run.log())
	}
	if s, err := l.Status(ctx); err == nil || errors.Is(err, ErrNotInstalled) {
		t.Fatalf("status %q %v", s, err)
	}
}

func TestLaunchdNotFoundIsAnAbsentJob(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{code: map[string]int{lPrint: notFoundExit}}
	l := newLaunchd(launchdSpec(dir), "/home", 501, run)
	_ = os.WriteFile(l.UnitPath(), []byte("x"), 0o644)
	if s, err := l.Status(context.Background()); err != nil || !strings.HasPrefix(s, "installed, stopped") {
		t.Fatalf("%q %v", s, err)
	}
	if err := l.Uninstall(context.Background()); err != nil || has(t, l.UnitPath()) || strings.Contains(run.log(), "bootout") {
		t.Fatalf("%v\n%s", err, run.log())
	}
}

// A failed update leaves the old job and the old file, so the retry still sees
// something to change; a failed bootstrap leaves nothing loaded.
func TestLaunchdFailedUpdateIsRetried(t *testing.T) {
	for name, fail := range map[string]string{"bootout": lBootout, "bootstrap": "launchctl bootstrap gui/501 %s/com.x.y.plist"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			run := &fakeRun{}
			l := newLaunchd(launchdSpec(dir), "/home", 501, run)
			l.sleep = func(time.Duration) {}
			oldPlist, _ := renderPlist("com.x.y", Unit{Program: "/old", Args: []string{"watch"}, StopTimeout: time.Second})
			_ = os.WriteFile(l.UnitPath(), oldPlist, 0o644)
			run.failOnce = map[string]bool{strings.Replace(fail, "%s", dir, 1): true}
			if err := l.Install(context.Background(), unit); err == nil {
				t.Fatal("a failing step reported success")
			}
			run.calls = nil
			if name == "bootstrap" {
				// The job was unloaded before bootstrap failed: it stays
				// stopped until the next start, and the plist is already new.
				run.gone = true
			} else {
				run.gone = false // bootout failed: the old job is still loaded
				if raw, _ := os.ReadFile(l.UnitPath()); !reflect.DeepEqual(raw, oldPlist) {
					t.Fatal("the plist changed although the old job is still loaded")
				}
			}
			if err := l.Install(context.Background(), unit); err != nil {
				t.Fatalf("retry: %v", err)
			}
			if got := strings.Contains(run.log(), "bootstrap"); got != (name == "bootout") {
				t.Fatalf("bootstrap in the retry = %v:\n%s", got, run.log())
			}
			want, _ := renderPlist("com.x.y", unit)
			if raw, _ := os.ReadFile(l.UnitPath()); !reflect.DeepEqual(raw, want) {
				t.Fatal("the plist is not the new unit after the retry")
			}
		})
	}
}

func TestSystemdFailedInstallPutsTheOldUnitBackAndTheRetryApplies(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{out: map[string]string{"systemctl --user is-active rex-agents.service": "active\n"}}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	old := renderUnit(Unit{Program: "/old", Args: []string{"watch"}, StopTimeout: time.Second, RestartDelay: time.Second})
	_ = os.WriteFile(s.UnitPath(), old, 0o644)
	run.failOnce = map[string]bool{sRestart: true}
	if err := s.Install(context.Background(), unit); err == nil {
		t.Fatal("a failing restart reported success")
	}
	if raw, _ := os.ReadFile(s.UnitPath()); !reflect.DeepEqual(raw, old) {
		t.Fatal("the old unit was not put back")
	}
	run.calls = nil
	if err := s.Install(context.Background(), unit); err != nil || !strings.Contains(run.log(), "restart rex-agents.service") {
		t.Fatalf("retry: %v\n%s", err, run.log())
	}
	if raw, _ := os.ReadFile(s.UnitPath()); !reflect.DeepEqual(raw, renderUnit(unit)) {
		t.Fatal("the unit is not the new one after the retry")
	}
}

func TestSystemdFailedFreshInstallLeavesNoUnit(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{failOnce: map[string]bool{"systemctl --user daemon-reload": true}}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	if err := s.Install(context.Background(), unit); err == nil || has(t, s.UnitPath()) {
		t.Fatalf("%v", err)
	}
}

func TestSystemdStatusTakesInactiveAndDisabledAsAnswersButNotAFailedQuery(t *testing.T) {
	dir := t.TempDir()
	run := &fakeRun{
		code: map[string]int{sIsActive: 3, sIsEnabled: 1},
		out:  map[string]string{sIsActive: "inactive\n", sIsEnabled: "disabled\n"},
	}
	s := newSystemd(Spec{Label: "com.x.rex-agents", Dir: dir}, "/h", run)
	_ = os.WriteFile(s.UnitPath(), []byte("x"), 0o644)
	if st, err := s.Status(context.Background()); err != nil || !strings.HasPrefix(st, "inactive, disabled") {
		t.Fatalf("%q %v", st, err)
	}
	run.out[sIsActive] = "Failed to connect to bus: No medium found\n"
	if st, err := s.Status(context.Background()); err == nil {
		t.Fatalf("a failed query was reported as %q", st)
	}
}

func TestExistsSeparatesAbsentFromUnreadable(t *testing.T) {
	dir := t.TempDir()
	if ok, err := exists(filepath.Join(dir, "none")); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	locked := filepath.Join(dir, "locked")
	_ = os.Mkdir(locked, 0o755)
	_ = os.WriteFile(filepath.Join(locked, "f"), nil, 0o644)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	if os.Geteuid() == 0 {
		t.Skip("root can read it")
	}
	if ok, err := exists(filepath.Join(locked, "f")); ok || err == nil {
		t.Fatalf("an unreadable path read as absent: %v %v", ok, err)
	}
}

func TestWriteFileLeavesOnlyTheFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "u")
	for _, s := range []string{"one", "two"} {
		if err := WriteFile(p, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Fatalf("%d entries", len(es))
	}
	if raw, _ := os.ReadFile(p); string(raw) != "two" {
		t.Fatalf("%q", raw)
	}
}
