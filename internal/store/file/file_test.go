//go:build unix

package file_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/file"
	"github.com/lapierrejl/rex-agents/internal/store/storetest"
)

var ctx = context.Background()

func open(t testing.TB, dir string, r core.Rules, clk clock.Clock) *file.Store {
	t.Helper()
	o := file.OptionsFrom(config.Defaults(), dir, clk, func(error) {})
	o.Rules = r
	s, err := file.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func roomy() core.Rules { return core.Rules{QueueEntries: 10000, QueueEntryBytes: 100} }

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T, r core.Rules) storetest.Stores {
		s := open(t, t.TempDir(), r, clock.Real{})
		return storetest.Stores{Mail: s.Mail(), Queue: s.Queue(), Marks: s.Marks(), Outbox: s.Outbox(), WatcherInfo: s.WatcherInfo()}
	})
}

func send(t testing.TB, m store.MailStore, p backend.PaneRef, subject string) uint64 {
	t.Helper()
	id, err := m.Send(ctx, p, store.Message{Subject: subject, SentAt: storetest.T0})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Rex ids carry a colon; any other character must also stay one path element
// and never collide, even on a case-insensitive filesystem.
func TestPaneIDsBecomeDistinctSafeDirectories(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	ids := []string{
		storetest.PaneA.Pane, "a", "A", "a/b", "a%2Fb", "..", ".", ".hidden", "a b", "ünï", "a\x00b", "a\\b", "CON:x",
	}
	for _, id := range ids {
		send(t, s.Mail(), backend.PaneRef{Host: "local", Pane: id}, id)
	}
	for _, id := range ids {
		got, err := s.Mail().Unread(ctx, backend.PaneRef{Host: "local", Pane: id})
		if err != nil || len(got) != 1 || got[0].Subject != id {
			t.Fatalf("pane %q read back %+v, %v", id, got, err)
		}
	}
	hosts, _ := os.ReadDir(filepath.Join(dir, "panes"))
	if len(hosts) != 1 {
		t.Fatalf("hosts = %v", hosts)
	}
	panes, _ := os.ReadDir(filepath.Join(dir, "panes", hosts[0].Name()))
	seen := map[string]bool{}
	for _, p := range panes {
		seen[strings.ToLower(p.Name())] = true
		if strings.HasPrefix(p.Name(), ".") || strings.ContainsAny(p.Name(), `/\:`) {
			t.Fatalf("unsafe directory name %q", p.Name())
		}
	}
	if len(seen) != len(ids) {
		t.Fatalf("%d ids made %d distinct directories", len(ids), len(seen))
	}
	if _, err := s.Mail().Unread(ctx, backend.PaneRef{Host: "local"}); err == nil {
		t.Fatal("an empty pane id was accepted")
	}
	if _, err := s.Mail().Unread(ctx, backend.PaneRef{Host: "local", Pane: strings.Repeat("x", 300)}); err == nil {
		t.Fatal("a pane id too long for a file name was accepted")
	}
}

func paneFile(t *testing.T, dir, name string) string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "panes", "*", "*", name))
	if len(m) != 1 {
		t.Fatalf("want one %s, found %v", name, m)
	}
	return m[0]
}

func TestNewerVersionIsRefusedAndLeftAlone(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	p := storetest.PaneA
	send(t, s.Mail(), p, "a")
	path := paneFile(t, dir, "mail.json")
	raw, _ := os.ReadFile(path)
	newer := strings.Replace(string(raw), `"version": 1`, `"version": 2`, 1)
	if newer == string(raw) {
		t.Fatal("test file has no version to bump")
	}
	os.WriteFile(path, []byte(newer), 0o644)

	var ve *file.VersionError
	if _, err := s.Mail().Send(ctx, p, store.Message{}); !errors.As(err, &ve) || ve.Found != 2 {
		t.Fatalf("send = %v", err)
	}
	if _, err := s.Mail().Unread(ctx, p); !errors.As(err, &ve) {
		t.Fatalf("unread = %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != newer {
		t.Fatal("a newer-version file was rewritten")
	}
}

func TestNewerOutboxVersionIsRefusedAndLeftAlone(t *testing.T) {
	dir := t.TempDir()
	r := roomy()
	r.OutboxMessages = 10
	o := open(t, dir, r, clock.Real{}).Outbox()
	m := store.HeldMail{ID: "m1", For: store.ForName("mac"), Host: "mac", Target: "worker", HeldAt: storetest.T0}
	if err := o.Hold(ctx, m); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "outbox", "mac.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	newer := strings.Replace(string(raw), `"version": 1`, `"version": 2`, 1)
	if newer == string(raw) {
		t.Fatal("test file has no version to bump")
	}
	os.WriteFile(path, []byte(newer), 0o600)

	var ve *file.VersionError
	if _, err := o.Held(ctx); !errors.As(err, &ve) {
		t.Fatalf("held = %v", err)
	}
	m.ID = "m2"
	if err := o.Hold(ctx, m); !errors.As(err, &ve) {
		t.Fatalf("hold = %v", err)
	}
	if err := o.Remove(ctx, store.ForName("mac"), "m1"); !errors.As(err, &ve) {
		t.Fatalf("remove = %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != newer {
		t.Fatal("a newer-version file was rewritten")
	}
}

func TestNewerWatcherInfoVersionIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "watcher.json")
	if err := os.WriteFile(path, []byte(`{"version": 2, "program_version": "v9"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var ve *file.VersionError
	if _, err := open(t, dir, roomy(), clock.Real{}).WatcherInfo().Get(ctx); !errors.As(err, &ve) {
		t.Fatalf("get = %v", err)
	}
}

func TestAnUnreadableOutboxFileIsNamedWithWhatToDo(t *testing.T) {
	dir := t.TempDir()
	r := roomy()
	r.OutboxMessages = 10
	o := open(t, dir, r, clock.Real{}).Outbox()
	if err := o.Hold(ctx, store.HeldMail{ID: "m1", For: store.ForName("mac"), Host: "mac", HeldAt: storetest.T0}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "outbox", "mac.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"held":   func() error { _, err := o.Held(ctx); return err }(),
		"remove": o.Remove(ctx, store.ForName("mac"), "m1"),
	} {
		if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "move it aside") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPruneDropsPanesWithNoOpenMailboxOnceQuietLongEnough(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(storetest.T0)
	s := open(t, dir, roomy(), clk)
	keep := config.Defaults().Limits.MailKeepClosed.Std()
	closed, live, marksOnly := storetest.PaneA, storetest.PaneB, backend.PaneRef{Host: "local", Pane: "block:marks"}
	send(t, s.Mail(), closed, "a")
	send(t, s.Mail(), live, "b")
	must(s.Queue().Add(ctx, closed, entryText("x")))
	if err := s.Mail().Close(ctx, closed, clk.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.Marks().Update(ctx, marksOnly, func(core.Marks) (core.Marks, error) { return core.Marks{NoticeMark: 1}, nil }); err != nil {
		t.Fatal(err)
	}

	clk.Advance(keep - time.Nanosecond)
	if got := must(s.Prune(ctx)); len(got) != 0 {
		t.Fatalf("pruned early: %v", got)
	}
	// A write after the close restarts the clock for that pane only.
	if err := s.Marks().Update(ctx, closed, func(core.Marks) (core.Marks, error) { return core.Marks{NoticeMark: 2}, nil }); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Nanosecond)
	got := must(s.Prune(ctx))
	if len(got) != 1 || got[0] != marksOnly {
		t.Fatalf("prune = %v, want only the pane with no mailbox", got)
	}
	clk.Advance(keep)
	got = must(s.Prune(ctx))
	if len(got) != 1 || got[0] != closed {
		t.Fatalf("prune = %v, want the closed pane", got)
	}
	if left := must(s.Queue().ListAll(ctx)); len(left) != 0 {
		t.Fatalf("the pruned pane kept queue entries: %v", left)
	}
	if u := must(s.Mail().Unread(ctx, live)); len(u) != 1 {
		t.Fatal("an open mailbox was pruned")
	}
}

// A pane that holds waiting entries is live work even with no mailbox.
func TestPruneKeepsAPaneWithQueueEntriesAndNoMailbox(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(storetest.T0)
	s := open(t, dir, roomy(), clk)
	keep := config.Defaults().Limits.MailKeepClosed.Std()
	busy, empty := storetest.PaneA, storetest.PaneB
	must(s.Queue().Add(ctx, busy, entryText("waiting")))
	if err := s.Marks().Update(ctx, empty, func(core.Marks) (core.Marks, error) { return core.Marks{NoticeMark: 1}, nil }); err != nil {
		t.Fatal(err)
	}
	clk.Advance(2 * keep)
	got := must(s.Prune(ctx))
	if len(got) != 1 || got[0] != empty {
		t.Fatalf("prune = %v, want only the pane with neither mailbox nor queue", got)
	}
	if left := must(s.Queue().List(ctx, busy)); len(left) != 1 {
		t.Fatalf("the live pane lost its queue: %v", left)
	}
	// Once its queue is empty it is quiet like any other.
	if err := s.Queue().Drop(ctx, busy); err != nil {
		t.Fatal(err)
	}
	clk.Advance(keep)
	if got := must(s.Prune(ctx)); len(got) != 1 || got[0] != busy {
		t.Fatalf("prune = %v", got)
	}
}

// A writer waiting for a lock in a directory Prune then deletes must not carry
// on holding a lock on the unlinked file.
func TestWriterWaitingAcrossAPruneWritesToTheLiveDirectory(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	p := storetest.PaneA
	send(t, s.Mail(), p, "old")
	mailPath := paneFile(t, dir, "mail.json")
	release := holdLock(t, mailPath)

	done := make(chan error, 1)
	go func() {
		_, err := s.Mail().Send(ctx, p, store.Message{Subject: "new"})
		done <- err
	}()
	time.Sleep(100 * time.Millisecond) // let the send start waiting
	if err := os.RemoveAll(filepath.Dir(mailPath)); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(patience):
		t.Fatal("send never finished")
	}
	got := must(s.Mail().Unread(ctx, p))
	if len(got) != 1 || got[0].Subject != "new" {
		t.Fatalf("unread = %+v", got)
	}
}

func TestMarkReadWithNoIdsCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	if err := s.Mail().MarkRead(ctx, storetest.PaneA, nil, storetest.T0); err != nil {
		t.Fatal(err)
	}
	if err := s.Queue().Drop(ctx, storetest.PaneA); err != nil {
		t.Fatal(err)
	}
	hosts, _ := os.ReadDir(filepath.Join(dir, "panes"))
	if len(hosts) != 0 {
		t.Fatalf("created %v", hosts)
	}
}

func TestStateIsOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	send(t, s.Mail(), storetest.PaneA, "a")
	must(s.Queue().Add(ctx, storetest.PaneA, entryText("x")))
	if err := s.Audit(ctx, file.Typing{Pane: storetest.PaneA, Action: "type"}); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(filepath.Join(dir), func(path string, d os.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v", path, fi.Mode())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestConcurrentWritersToOnePaneLoseNothing(t *testing.T) {
	s := open(t, t.TempDir(), roomy(), clock.Real{})
	p := storetest.PaneA
	const writers, each = 8, 12
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Each writer opens its own view, as separate CLI calls would.
			for i := range each {
				if _, err := s.Mail().Send(ctx, p, store.Message{Subject: fmt.Sprint(w, "-", i)}); err != nil {
					t.Error(err)
				}
				if _, err := s.Queue().Add(ctx, p, core.Entry{Text: fmt.Sprint(w, "-", i)}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	checkAll(t, s, p, writers*each)
}

// checkAll: n mails numbered 1..n once each, and n queue entries with unique ids.
func checkAll(t *testing.T, s *file.Store, p backend.PaneRef, n int) {
	t.Helper()
	msgs := must(s.Mail().Unread(ctx, p))
	subjects := map[string]bool{}
	for i, m := range msgs {
		if m.ID != uint64(i+1) {
			t.Fatalf("message %d has id %d", i, m.ID)
		}
		subjects[m.Subject] = true
	}
	if len(msgs) != n || len(subjects) != n {
		t.Fatalf("%d messages, %d distinct subjects, want %d", len(msgs), len(subjects), n)
	}
	ids := map[string]bool{}
	for _, e := range must(s.Queue().List(ctx, p)) {
		ids[e.ID] = true
	}
	if len(ids) != n {
		t.Fatalf("%d distinct queue ids, want %d", len(ids), n)
	}
}

const (
	envDir  = "REX_AGENTS_TEST_STORE_DIR"
	envMode = "REX_AGENTS_TEST_STORE_MODE"
	envTag  = "REX_AGENTS_TEST_STORE_TAG"
	// envParent is the parent test process; the child stops when it is gone.
	envParent = "REX_AGENTS_TEST_STORE_PARENT"
	// childLife bounds a child whose parent cannot signal it.
	childLife = 2 * time.Minute
	perProc   = 15
)

var helperPanes = []backend.PaneRef{
	storetest.PaneA, storetest.PaneB, {Host: "local", Pane: "block:03"},
}

// TestHelperProcess is the child of the multi-process tests, not a test.
func TestHelperProcess(t *testing.T) {
	dir := os.Getenv(envDir)
	if dir == "" {
		t.Skip("child process only")
	}
	s := open(t, dir, roomy(), clock.Real{})
	p, tag := storetest.PaneA, os.Getenv(envTag)
	parent, end := os.Getenv(envParent), time.Now().Add(childLife)
	for i := 0; os.Getenv(envMode) == "forever" || i < perProc; i++ {
		if fmt.Sprint(os.Getppid()) != parent || time.Now().After(end) {
			return
		}
		sub := fmt.Sprint(tag, "-", i)
		if os.Getenv(envMode) == "panes" {
			for _, hp := range helperPanes {
				if _, err := s.Queue().Add(ctx, hp, core.Entry{Text: sub}); err != nil {
					t.Fatal(err)
				}
			}
			continue
		}
		if _, err := s.Mail().Send(ctx, p, store.Message{Subject: sub}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Queue().Add(ctx, p, core.Entry{Text: sub}); err != nil {
			t.Fatal(err)
		}
		if err := s.Audit(ctx, file.Typing{Pane: p, Action: "type", EntryID: sub, StateBefore: "idle"}); err != nil {
			t.Fatal(err)
		}
	}
}

// startChild starts a helper and kills it when the test ends, however it ends.
func startChild(t *testing.T, dir, mode, tag string) *exec.Cmd {
	t.Helper()
	c := child(dir, mode, tag)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	return c
}

func child(dir, mode, tag string) *exec.Cmd {
	c := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	c.Env = append(os.Environ(), envDir+"="+dir, envMode+"="+mode, envTag+"="+tag, envParent+"="+fmt.Sprint(os.Getpid()))
	return c
}

func runChildren(t *testing.T, dir, mode string, procs int) {
	t.Helper()
	var cmds []*exec.Cmd
	for i := range procs {
		cmds = append(cmds, startChild(t, dir, mode, fmt.Sprint("p", i)))
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSeparateProcessesWritingOnePaneLoseNothing(t *testing.T) {
	dir := t.TempDir()
	const procs = 4
	runChildren(t, dir, "count", procs)
	checkAll(t, open(t, dir, roomy(), clock.Real{}), storetest.PaneA, procs*perProc)
}

// Queue ids come from one counter shared by every pane; writers on different
// panes only meet there.
func TestSeparateProcessesOnDifferentPanesGetUniqueQueueIDs(t *testing.T) {
	dir := t.TempDir()
	const procs = 4
	runChildren(t, dir, "panes", procs)
	s := open(t, dir, roomy(), clock.Real{})
	ids := map[string]bool{}
	for _, pe := range must(s.Queue().ListAll(ctx)) {
		ids[pe.Entry.ID] = true
	}
	if want := procs * perProc * len(helperPanes); len(ids) != want {
		t.Fatalf("%d distinct queue ids, want %d", len(ids), want)
	}
}

// audit.jsonl takes one write per line, so lines from several processes are
// never torn. (The state-dir lock is not what this checks.)
func TestAuditLinesFromSeveralProcessesAreWhole(t *testing.T) {
	dir := t.TempDir()
	const procs = 4
	runChildren(t, dir, "count", procs)
	lines := auditLines(t, dir)
	if len(lines) != procs*perProc {
		t.Fatalf("%d audit lines, want %d", len(lines), procs*perProc)
	}
	for _, l := range lines {
		if l["version"] != float64(1) || l["action"] != "type" || l["state_before"] != "idle" {
			t.Fatalf("audit line = %v", l)
		}
	}
}

func auditLines(t *testing.T, dir string) []map[string]any {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l map[string]any
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("torn audit line %q: %v", sc.Text(), err)
		}
		out = append(out, l)
	}
	return out
}

func TestWriterKilledMidStreamLeavesStoreUsable(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	c := startChild(t, dir, "forever", "k")
	deadline := time.Now().Add(30 * time.Second)
	for len(must(s.Mail().Unread(ctx, storetest.PaneA))) < 20 {
		if time.Now().After(deadline) {
			t.Fatal("child wrote nothing")
		}
	}
	c.Process.Signal(syscall.SIGKILL)
	c.Wait()

	before := must(s.Mail().Unread(ctx, storetest.PaneA))
	for i, m := range before {
		if m.ID != uint64(i+1) {
			t.Fatalf("message %d has id %d", i, m.ID)
		}
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	id, err := s.Mail().Send(tctx, storetest.PaneA, store.Message{Subject: "after"})
	if err != nil || id != uint64(len(before)+1) {
		t.Fatalf("send after kill = %d, %v", id, err)
	}
	auditLines(t, dir)
}

func TestCancelledContextStopsWaitingForTheLock(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy(), clock.Real{})
	send(t, s.Mail(), storetest.PaneA, "a")
	held := holdLock(t, paneFile(t, dir, "mail.json"))
	released := false
	defer func() {
		if !released {
			held()
		}
	}()
	c, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		_, err := s.Mail().Send(c, storetest.PaneA, store.Message{})
		errc <- err
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("send = %v", err)
		}
	case <-time.After(patience):
		t.Fatal("send kept waiting for the lock after its context ended")
	}
	held()
	released = true
	if _, err := s.Mail().Send(ctx, storetest.PaneA, store.Message{}); err != nil {
		t.Fatalf("send after the lock was released: %v", err)
	}
	if n := len(must(s.Mail().Unread(ctx, storetest.PaneA))); n != 2 {
		t.Fatalf("the abandoned send wrote anyway: %d messages", n)
	}
}

// holdLock takes the pane's flock from outside the store, as another process would.
func holdLock(t *testing.T, mailPath string) (release func()) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(filepath.Dir(mailPath), ".lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() { f.Close() }
}

func entryText(s string) core.Entry { return core.Entry{Text: s} }

// A pane closed with unread mail must stay quiet on disk: a rewrite moves the
// pane's last-touched time, which wakes the watcher and keeps Prune away.
func TestClosingAClosedMailboxWritesNothingAndPruneStillRemovesIt(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(storetest.T0)
	s := open(t, dir, roomy(), clk)
	p := storetest.PaneA
	send(t, s.Mail(), p, "unread")
	if err := s.Mail().Close(ctx, p, clk.Now()); err != nil {
		t.Fatal(err)
	}
	snapshot := func() map[string]string {
		out := map[string]string{}
		_ = filepath.WalkDir(filepath.Join(dir, "panes"), func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && !strings.HasSuffix(path, ".lock") {
				b, _ := os.ReadFile(path)
				info, _ := d.Info()
				out[path] = fmt.Sprintf("%s %d", b, info.ModTime().UnixNano())
			}
			return nil
		})
		return out
	}
	before := snapshot()
	clk.Advance(time.Hour)
	for i := 0; i < 3; i++ {
		if err := s.Mail().Close(ctx, p, clk.Now()); err != nil {
			t.Fatal(err)
		}
		sum := must(s.Mail().Summary(ctx, p))
		if !sum.Closed || len(sum.Unread) != 0 {
			t.Fatalf("%+v", sum)
		}
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("closing again wrote: before %v after %v", before, after)
	}
	clk.Advance(config.Defaults().Limits.MailKeepClosed.Std())
	if got := must(s.Prune(ctx)); len(got) != 1 || got[0].Pane != p.Pane {
		t.Fatalf("a closed mailbox holding unread mail must be pruned: %v", got)
	}
}

func TestMailHeldByIDIsKeptApartFromTheFilesAnOlderBuildReads(t *testing.T) {
	dir := t.TempDir()
	r := roomy()
	r.OutboxMessages = 10
	o := open(t, dir, r, clock.Real{}).Outbox()
	for _, m := range []store.HeldMail{
		{ID: "m1", For: store.ForName("mac"), Host: "mac", HeldAt: storetest.T0},
		{ID: "m2", For: store.ForID("h-mac"), Host: "mini", HeldAt: storetest.T0},
	} {
		if err := o.Hold(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	var named, byID map[string]any
	for path, doc := range map[string]*map[string]any{
		filepath.Join(dir, "outbox", "mac.json"):            &named,
		filepath.Join(dir, "outbox", "by-id", "h-mac.json"): &byID,
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, doc); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := named["host_id"]; ok || named["host"] != "mac" || named["messages"].([]any)[0].(map[string]any)["host"] != nil {
		t.Fatalf("the named file is not as an older build writes it: %v", named)
	}
	if byID["host_id"] != "h-mac" || byID["messages"].([]any)[0].(map[string]any)["host"] != "mini" {
		t.Fatalf("by-id file %v", byID)
	}
}
