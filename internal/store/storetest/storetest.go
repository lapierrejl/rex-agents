// Package storetest is the behaviour contract every store implementation must
// pass: the memory store and the file store run the same cases.
package storetest

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// Stores is one fresh, empty set of stores built with the given queue limits.
type Stores struct {
	Mail        store.MailStore
	Queue       store.QueueStore
	Marks       store.MarkStore
	Outbox      store.Outbox
	WatcherInfo store.WatcherInfoStore
}

type Factory func(t *testing.T, r core.Rules) Stores

var (
	// PaneA uses the id shape Rex gives: a prefix, a colon and a UUID.
	PaneA = backend.PaneRef{Host: "local", Session: "s1", Pane: "block:01a1f00a-5794-7e82-a03c-c5049f1f9e68"}
	PaneB = backend.PaneRef{Host: "local", Session: "s1", Pane: "block:02b2f00a-5794-7e82-a03c-c5049f1f9e68"}
	// PaneAOther is PaneA seen from another session: the same pane.
	PaneAOther = backend.PaneRef{Host: "local", Session: "s2", Pane: PaneA.Pane}
	// T0 is not UTC: a store that drops the zone and reads the time back as UTC changes the instant.
	T0 = time.Date(2026, 12, 7, 9, 0, 0, 0, time.FixedZone("UTC+5:30", 5*3600+1800))
)

// Times are compared as instants: a store may give them back in another zone.
func utcMsgs(ms []store.Message) []store.Message {
	out := make([]store.Message, len(ms))
	for i, m := range ms {
		m.SentAt, m.ReadAt = m.SentAt.UTC(), m.ReadAt.UTC()
		out[i] = m
	}
	return out
}

func utcEntries(es []core.Entry) []core.Entry {
	out := make([]core.Entry, len(es))
	for i, e := range es {
		e.QueuedAt, e.TypedAt = e.QueuedAt.UTC(), e.TypedAt.UTC()
		out[i] = e
	}
	return out
}

func utcMarks(m core.Marks) core.Marks {
	m.LastTypedAt, m.LastWakeAt, m.ReleasedAt = m.LastTypedAt.UTC(), m.LastWakeAt.UTC(), m.ReleasedAt.UTC()
	m.StartedAt = m.StartedAt.UTC()
	m.TurnEndedAt, m.TurnStartedAt = m.TurnEndedAt.UTC(), m.TurnStartedAt.UTC()
	return m
}

func rules() core.Rules {
	return core.Rules{QueueEntries: 2, QueueEntryBytes: 8, OutboxMessages: 3}
}

// Run runs the whole contract.
func Run(t *testing.T, f Factory) {
	t.Run("mail", func(t *testing.T) { mail(t, f) })
	t.Run("identity", func(t *testing.T) { identity(t, f) })
	t.Run("queue", func(t *testing.T) { queue(t, f) })
	t.Run("marks", func(t *testing.T) { marks(t, f) })
	t.Run("outbox", func(t *testing.T) { outbox(t, f) })
	t.Run("watcher info", func(t *testing.T) { watcherInfo(t, f) })
}

func msg(subject string) store.Message {
	return store.Message{
		From:    store.Sender{Pane: PaneB, Label: "orch: ünï \"q\""},
		Subject: subject,
		Body:    "line one\nline two",
		SentAt:  T0,
	}
}

// must returns v, or panics (the test fails with the stack) when err is set.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func mail(t *testing.T, f Factory) {
	ctx := context.Background()

	t.Run("ids count per mailbox and unread keeps the message intact", func(t *testing.T) {
		m := f(t, rules()).Mail
		if id := must(m.Send(ctx, PaneA, msg("a"))); id != 1 {
			t.Fatalf("first id = %d", id)
		}
		if id := must(m.Send(ctx, PaneA, msg("b"))); id != 2 {
			t.Fatalf("second id = %d", id)
		}
		if id := must(m.Send(ctx, PaneB, msg("c"))); id != 1 {
			t.Fatalf("other mailbox id = %d", id)
		}
		got := must(m.Unread(ctx, PaneA))
		want := msg("a")
		want.ID = 1
		if len(got) != 2 || !reflect.DeepEqual(utcMsgs(got)[0], utcMsgs([]store.Message{want})[0]) {
			t.Fatalf("unread = %+v, want first %+v", got, want)
		}
	})

	t.Run("mark read hides messages and an unknown id changes nothing", func(t *testing.T) {
		m := f(t, rules()).Mail
		for _, s := range []string{"a", "b"} {
			must(m.Send(ctx, PaneA, msg(s)))
		}
		if err := m.MarkRead(ctx, PaneA, []uint64{1, 9}, T0); err == nil {
			t.Fatal("marking an unknown id succeeded")
		}
		if got := must(m.Unread(ctx, PaneA)); len(got) != 2 {
			t.Fatalf("a failed mark read changed %d messages", 2-len(got))
		}
		if err := m.MarkRead(ctx, PaneA, []uint64{1}, T0); err != nil {
			t.Fatal(err)
		}
		got := must(m.Unread(ctx, PaneA))
		if len(got) != 1 || got[0].ID != 2 {
			t.Fatalf("unread = %+v", got)
		}
	})

	t.Run("a closed mailbox refuses mail but stays readable", func(t *testing.T) {
		m := f(t, rules()).Mail
		must(m.Send(ctx, PaneA, msg("a")))
		if err := m.Close(ctx, PaneA, T0); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Send(ctx, PaneA, msg("b")); !errors.Is(err, store.ErrUndeliverable) {
			t.Fatalf("send to closed = %v", err)
		}
		if got := must(m.Unread(ctx, PaneA)); len(got) != 1 {
			t.Fatalf("closed mailbox lost its mail: %+v", got)
		}
	})

	t.Run("a closed mailbox summarises as closed with nothing unread, and closing again is harmless", func(t *testing.T) {
		m := f(t, rules()).Mail
		must(m.Send(ctx, PaneA, msg("a")))
		if err := m.Close(ctx, PaneA, T0); err != nil {
			t.Fatal(err)
		}
		if err := m.Close(ctx, PaneA, T0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if sum := must(m.Summary(ctx, PaneA)); !sum.Closed || len(sum.Unread) != 0 {
			t.Fatalf("summary = %+v", sum)
		}
		if sum := must(m.Summary(ctx, PaneB)); sum.Closed {
			t.Fatal("B was never closed")
		}
	})

	t.Run("summary names unread items without subject or body", func(t *testing.T) {
		m := f(t, rules()).Mail
		must(m.Send(ctx, PaneA, msg("secret")))
		must(m.Send(ctx, PaneA, msg("secret")))
		must(m.Send(ctx, PaneB, msg("other")))
		if err := m.MarkRead(ctx, PaneA, []uint64{1}, T0); err != nil {
			t.Fatal(err)
		}
		got := must(m.Summary(ctx, PaneA))
		want := core.MailSummary{Unread: []core.MailItem{{ID: 2, Sender: msg("").From.Label, SentAt: T0}}}
		if len(got.Unread) != 1 || got.Unread[0].ID != 2 || got.Unread[0].Sender != want.Unread[0].Sender || !got.Unread[0].SentAt.Equal(T0) {
			t.Fatalf("summary = %+v, want %+v", got, want)
		}
	})

	t.Run("a resend from the same host is stored once and reports the stored id", func(t *testing.T) {
		m := f(t, rules()).Mail
		remote := func(host, id string) store.Message {
			x := msg("r")
			x.From = store.Sender{Pane: backend.PaneRef{Host: host, Pane: "block:far"}, Label: "orch"}
			x.OriginID = id
			return x
		}
		must(m.Send(ctx, PaneA, msg("local")))
		if id := must(m.Send(ctx, PaneA, remote("mac", "m1"))); id != 2 {
			t.Fatalf("first send id = %d", id)
		}
		if id := must(m.Send(ctx, PaneA, remote("mac", "m1"))); id != 2 {
			t.Fatalf("resend id = %d, want the stored 2", id)
		}
		if id := must(m.Send(ctx, PaneA, remote("box", "m1"))); id != 3 {
			t.Fatalf("same id from another host = %d, want a new message", id)
		}
		got := must(m.Unread(ctx, PaneA))
		if len(got) != 3 || got[1].OriginID != "m1" || got[0].OriginID != "" {
			t.Fatalf("unread = %+v", got)
		}
		sum := must(m.Summary(ctx, PaneA))
		if sum.Unread[0].Host != "" || sum.Unread[1].Host != "mac" || sum.Unread[1].Sender != "orch" {
			t.Fatalf("summary = %+v", sum)
		}
	})

	t.Run("a resend known by id is stored once though it was stored by the name it claimed", func(t *testing.T) {
		m := f(t, rules()).Mail
		from := func(host, hostID string) store.Message {
			x := msg("r")
			x.From = store.Sender{Pane: backend.PaneRef{Host: host, Pane: "block:far"}, Label: "orch", HostID: hostID}
			x.OriginID = "m1"
			return x
		}
		must(m.Send(ctx, PaneA, from("b-name", "")))
		again := from("work", "h-b")
		again.From.Claimed = "b-name"
		if id := must(m.Send(ctx, PaneA, again)); id != 1 {
			t.Fatalf("resend id = %d, want the stored 1", id)
		}
		must(m.Send(ctx, PaneA, msg("s")))
		x := from("work", "h-b")
		x.OriginID = "m2"
		must(m.Send(ctx, PaneA, x))
		got := must(m.Unread(ctx, PaneA))
		if len(got) != 3 || got[2].From.HostID != "h-b" || got[2].From.Pane.Host != "work" {
			t.Fatalf("unread = %+v", got)
		}
	})

	t.Run("a resend by name is stored once though the first copy was kept by id", func(t *testing.T) {
		m := f(t, rules()).Mail
		first := msg("r")
		first.From = store.Sender{Pane: backend.PaneRef{Host: "wm", Pane: "block:far"}, Label: "orch", HostID: "h-mac", Claimed: "mac"}
		first.OriginID = "m1"
		must(m.Send(ctx, PaneA, first))
		again := first
		again.From.Pane.Host, again.From.HostID = "mac", ""
		if id := must(m.Send(ctx, PaneA, again)); id != 1 {
			t.Fatalf("resend id = %d, want the stored 1", id)
		}
	})

	t.Run("an empty mailbox reads empty", func(t *testing.T) {
		m := f(t, rules()).Mail
		if got := must(m.Unread(ctx, PaneA)); len(got) != 0 {
			t.Fatalf("unread = %+v", got)
		}
	})
}

func identity(t *testing.T, f Factory) {
	ctx := context.Background()
	st := f(t, rules())

	// One pane, written and read under two sessions.
	must(st.Mail.Send(ctx, PaneA, msg("a")))
	if got := must(st.Mail.Unread(ctx, PaneAOther)); len(got) != 1 {
		t.Fatalf("mail written under s1 is not seen under s2: %+v", got)
	}
	if err := st.Mail.Close(ctx, PaneAOther, T0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Mail.Send(ctx, PaneA, msg("b")); !errors.Is(err, store.ErrUndeliverable) {
		t.Fatalf("close under s2 did not close the mailbox seen under s1: %v", err)
	}

	e1 := must(st.Queue.Add(ctx, PaneA, core.Entry{Text: "one"}))
	must(st.Queue.Add(ctx, PaneAOther, core.Entry{Text: "two"}))
	if _, err := st.Queue.Add(ctx, PaneA, core.Entry{Text: "three"}); !errors.Is(err, core.ErrQueueFull) {
		t.Fatalf("the two sessions have separate queue limits: %v", err)
	}
	for _, p := range []backend.PaneRef{PaneA, PaneAOther} {
		if got := must(st.Queue.List(ctx, p)); len(got) != 2 {
			t.Fatalf("list(%v) = %+v", p, got)
		}
	}
	if got := must(st.Queue.ListAll(ctx)); len(got) != 2 {
		t.Fatalf("list of all = %+v", got)
	}
	pane, _, err := st.Queue.Remove(ctx, e1.ID, store.Removed, T0)
	if err != nil || pane != PaneA {
		t.Fatalf("remove returned pane %+v, %v; want the session first recorded, %+v", pane, err, PaneA)
	}

	if err := st.Marks.Update(ctx, PaneA, func(core.Marks) (core.Marks, error) { return core.Marks{NoticeMark: 3}, nil }); err != nil {
		t.Fatal(err)
	}
	if got := must(st.Marks.Get(ctx, PaneAOther)); got.NoticeMark != 3 {
		t.Fatalf("marks under s2 = %+v", got)
	}
	if err := st.Queue.Drop(ctx, PaneAOther); err != nil {
		t.Fatal(err)
	}
	if got := must(st.Queue.List(ctx, PaneA)); len(got) != 0 {
		t.Fatalf("drop under s2 left %+v", got)
	}
}

func queue(t *testing.T, f Factory) {
	ctx := context.Background()
	entry := func(text string) core.Entry {
		return core.Entry{Text: text, By: "orch", QueuedAt: T0}
	}

	t.Run("an entry keeps the host id of the machine it was queued from", func(t *testing.T) {
		q := f(t, rules()).Queue
		e := entry("one")
		e.By, e.ByHostID = "orch@work", "h-b"
		must(q.Add(ctx, PaneA, e))
		if got := must(q.List(ctx, PaneA)); len(got) != 1 || got[0].ByHostID != "h-b" || got[0].By != "orch@work" {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("add assigns a waiting state and ids unique across panes, in order", func(t *testing.T) {
		q := f(t, rules()).Queue
		a1 := must(q.Add(ctx, PaneA, entry("one")))
		a2 := must(q.Add(ctx, PaneA, entry("two")))
		b1 := must(q.Add(ctx, PaneB, entry("three")))
		if a1.State != core.EntryWaiting || a1.Text != "one" || a1.By != "orch" || !a1.QueuedAt.Equal(T0) {
			t.Fatalf("entry = %+v", a1)
		}
		if a1.ID == "" || a1.ID == a2.ID || a1.ID == b1.ID || a2.ID == b1.ID {
			t.Fatalf("ids not unique: %q %q %q", a1.ID, a2.ID, b1.ID)
		}
		got := must(q.List(ctx, PaneA))
		if !reflect.DeepEqual(utcEntries(got), utcEntries([]core.Entry{a1, a2})) {
			t.Fatalf("list = %+v", got)
		}
		if all := must(q.ListAll(ctx)); len(all) != 3 {
			t.Fatalf("list of all = %+v", all)
		}
	})

	t.Run("list of all panes is ordered by host and pane id, then queue order", func(t *testing.T) {
		q := f(t, rules()).Queue
		other := backend.PaneRef{Host: "remote", Pane: "block:00"}
		for _, x := range []struct {
			p    backend.PaneRef
			text string
		}{{PaneB, "b1"}, {PaneA, "a1"}, {other, "r1"}, {PaneB, "b2"}, {PaneA, "a2"}} {
			must(q.Add(ctx, x.p, entry(x.text)))
		}
		var got []string
		for _, pe := range must(q.ListAll(ctx)) {
			got = append(got, pe.Entry.Text)
		}
		if want := []string{"a1", "a2", "b1", "b2", "r1"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("order = %v, want %v", got, want)
		}
	})

	t.Run("add first puts the entry ahead of the pane's entries, whatever their state, under the same limits", func(t *testing.T) {
		q := f(t, rules()).Queue
		b1 := must(q.Add(ctx, PaneB, entry("b1")))
		a1 := must(q.Add(ctx, PaneA, entry("a1")))
		a1.State = core.EntryStalled
		if err := q.Update(ctx, a1); err != nil {
			t.Fatal(err)
		}
		first := must(q.AddFirst(ctx, PaneA, entry("first")))
		if first.State != core.EntryWaiting || first.ID == "" || first.ID == a1.ID || first.ID == b1.ID {
			t.Fatalf("entry = %+v", first)
		}
		var got []string
		for _, e := range must(q.List(ctx, PaneA)) {
			got = append(got, e.Text)
		}
		if want := []string{"first", "a1"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("pane A = %v, want %v", got, want)
		}
		if got := must(q.List(ctx, PaneB)); len(got) != 1 || got[0].ID != b1.ID {
			t.Fatalf("pane B = %+v", got)
		}
		if _, err := q.AddFirst(ctx, PaneA, entry("third")); !errors.Is(err, core.ErrQueueFull) {
			t.Fatalf("add first to a full queue = %v", err)
		}
	})

	t.Run("add enforces the limits", func(t *testing.T) {
		q := f(t, rules()).Queue
		for text, want := range map[string]error{"": core.ErrEmptyEntry, "123456789": core.ErrEntryTooLarge} {
			if _, err := q.Add(ctx, PaneA, entry(text)); !errors.Is(err, want) {
				t.Fatalf("add %q = %v, want %v", text, err, want)
			}
		}
		must(q.Add(ctx, PaneA, entry("one")))
		must(q.Add(ctx, PaneA, entry("two")))
		if _, err := q.Add(ctx, PaneA, entry("three")); !errors.Is(err, core.ErrQueueFull) {
			t.Fatalf("third add = %v", err)
		}
		if _, err := q.Add(ctx, PaneB, entry("three")); err != nil {
			t.Fatalf("another pane's queue was full: %v", err)
		}
	})

	t.Run("remove returns the entry and its pane", func(t *testing.T) {
		q := f(t, rules()).Queue
		must(q.Add(ctx, PaneA, entry("one")))
		b := must(q.Add(ctx, PaneB, entry("two")))
		pane, got, err := q.Remove(ctx, b.ID, store.Removed, T0)
		if err != nil || pane != PaneB || !reflect.DeepEqual(utcEntries([]core.Entry{got}), utcEntries([]core.Entry{b})) {
			t.Fatalf("remove = %+v %+v %v", pane, got, err)
		}
		if left := must(q.ListAll(ctx)); len(left) != 1 {
			t.Fatalf("left = %+v", left)
		}
		if _, _, err := q.Remove(ctx, b.ID, store.Removed, T0); !errors.Is(err, store.ErrNoEntry) {
			t.Fatalf("second remove = %v", err)
		}
	})

	t.Run("update replaces the entry in place", func(t *testing.T) {
		q := f(t, rules()).Queue
		must(q.Add(ctx, PaneA, entry("one")))
		e := must(q.Add(ctx, PaneA, entry("two")))
		e = e.MarkTyped(T0.Add(time.Minute))
		if err := q.Update(ctx, e); err != nil {
			t.Fatal(err)
		}
		got := must(q.List(ctx, PaneA))
		if len(got) != 2 || !reflect.DeepEqual(utcEntries(got)[1], utcEntries([]core.Entry{e})[0]) || got[0].State != core.EntryWaiting {
			t.Fatalf("list = %+v", got)
		}
		e.ID = "nope"
		if err := q.Update(ctx, e); !errors.Is(err, store.ErrNoEntry) {
			t.Fatalf("update unknown = %v", err)
		}
	})

	t.Run("claim moves a waiting entry once; a second claim loses", func(t *testing.T) {
		q := f(t, rules()).Queue
		e := must(q.Add(ctx, PaneA, core.Entry{Text: "x", QueuedAt: T0}))
		claimed := e.MarkTyped(T0.Add(time.Second))
		if err := q.Claim(ctx, claimed); err != nil {
			t.Fatal(err)
		}
		if err := q.Claim(ctx, claimed); !errors.Is(err, store.ErrNotWaiting) {
			t.Fatalf("second claim = %v", err)
		}
		if got := must(q.List(ctx, PaneA)); len(got) != 1 || got[0].State != core.EntryDelivering {
			t.Fatalf("%+v", got)
		}
		stalled := claimed
		stalled.State = core.EntryStalled
		if err := q.Update(ctx, stalled); err != nil {
			t.Fatal(err)
		}
		if err := q.Claim(ctx, claimed); !errors.Is(err, store.ErrNotWaiting) {
			t.Fatalf("claim of a stalled entry = %v", err)
		}
		if err := q.Claim(ctx, core.Entry{ID: "q99"}); !errors.Is(err, store.ErrNoEntry) {
			t.Fatalf("claim of nothing = %v", err)
		}
	})

	t.Run("claim has one winner among concurrent typers", func(t *testing.T) {
		q := f(t, rules()).Queue
		e := must(q.Add(ctx, PaneA, core.Entry{Text: "x", QueuedAt: T0}))
		var wins atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if q.Claim(ctx, e.MarkTyped(T0)) == nil {
					wins.Add(1)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("%d claims won", wins.Load())
		}
	})

	t.Run("list all gives each entry its pane, in list order", func(t *testing.T) {
		q := f(t, core.Rules{QueueEntries: 5, QueueEntryBytes: 8}).Queue
		must(q.Add(ctx, PaneB, core.Entry{Text: "b1"}))
		must(q.Add(ctx, PaneA, core.Entry{Text: "a1"}))
		must(q.Add(ctx, PaneA, core.Entry{Text: "a2"}))
		var got []string
		for _, pe := range must(q.ListAll(ctx)) {
			got = append(got, pe.Pane.Pane+"/"+pe.Entry.Text)
		}
		want := []string{PaneA.Pane + "/a1", PaneA.Pane + "/a2", PaneB.Pane + "/b1"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%v, want %v", got, want)
		}
	})

	t.Run("drop clears one pane only", func(t *testing.T) {
		q := f(t, rules()).Queue
		must(q.Add(ctx, PaneA, entry("one")))
		must(q.Add(ctx, PaneB, entry("two")))
		if err := q.Drop(ctx, PaneA); err != nil {
			t.Fatal(err)
		}
		if got := must(q.List(ctx, PaneA)); len(got) != 0 {
			t.Fatalf("A = %+v", got)
		}
		if got := must(q.List(ctx, PaneB)); len(got) != 1 {
			t.Fatalf("B = %+v", got)
		}
		if err := q.Drop(ctx, backend.PaneRef{Host: "local", Pane: "never-seen"}); err != nil {
			t.Fatalf("drop of an unknown pane: %v", err)
		}
	})

	t.Run("find gives the live entry, then the finished record with its outcome", func(t *testing.T) {
		q := f(t, rules()).Queue
		e := must(q.Add(ctx, PaneB, entry("one")))
		pane, got, fin, err := q.Find(ctx, e.ID)
		if err != nil || pane != PaneB || fin != nil || got.ID != e.ID || got.State != core.EntryWaiting {
			t.Fatalf("find live = %+v %+v %+v %v", pane, got, fin, err)
		}
		typed := e.MarkTyped(T0.Add(time.Minute))
		if err := q.Claim(ctx, typed); err != nil {
			t.Fatal(err)
		}
		at := T0.Add(2 * time.Minute)
		must3(q.Remove(ctx, e.ID, store.Taken, at))
		pane, _, fin, err = q.Find(ctx, e.ID)
		want := store.Finished{ID: e.ID, Outcome: store.Taken, QueuedAt: T0.UTC(), TypedAt: typed.TypedAt.UTC(), At: at.UTC()}
		if err != nil || pane != PaneB || fin == nil || utcFinished(*fin) != want {
			t.Fatalf("find finished = %+v %+v %v, want %+v", pane, fin, err, want)
		}
		r := must(q.Add(ctx, PaneB, entry("two")))
		must3(q.Remove(ctx, r.ID, store.Removed, at))
		if _, _, fin, _ := q.Find(ctx, r.ID); fin == nil || fin.Outcome != store.Removed || !fin.TypedAt.IsZero() {
			t.Fatalf("removed before typing = %+v", fin)
		}
		if _, _, _, err := q.Find(ctx, "q999"); !errors.Is(err, store.ErrNoEntry) {
			t.Fatalf("find unknown = %v", err)
		}
	})

	t.Run("finished keeps the newest QueueEntries records per pane", func(t *testing.T) {
		q := f(t, rules()).Queue
		var ids []string
		for _, text := range []string{"a", "b", "c"} {
			e := must(q.Add(ctx, PaneA, entry(text)))
			must3(q.Remove(ctx, e.ID, store.Taken, T0))
			ids = append(ids, e.ID)
		}
		if _, _, _, err := q.Find(ctx, ids[0]); !errors.Is(err, store.ErrNoEntry) {
			t.Fatalf("oldest record was kept: %v", err)
		}
		for _, id := range ids[1:] {
			if _, _, fin, err := q.Find(ctx, id); err != nil || fin == nil {
				t.Fatalf("find %s = %+v %v", id, fin, err)
			}
		}
	})

	t.Run("finished lists one pane's records, oldest first", func(t *testing.T) {
		q := f(t, rules()).Queue
		a1 := must(q.Add(ctx, PaneA, entry("a1")))
		b1 := must(q.Add(ctx, PaneB, entry("b1")))
		a2 := must(q.Add(ctx, PaneA, entry("a2")))
		for _, id := range []string{a2.ID, b1.ID, a1.ID} {
			must3(q.Remove(ctx, id, store.Taken, T0))
		}
		var got []string
		for _, fin := range must(q.Finished(ctx, PaneAOther)) {
			got = append(got, fin.ID)
		}
		if want := []string{a2.ID, a1.ID}; !reflect.DeepEqual(got, want) {
			t.Fatalf("finished = %v, want %v", got, want)
		}
	})

	t.Run("drop clears the finished records", func(t *testing.T) {
		q := f(t, rules()).Queue
		e := must(q.Add(ctx, PaneA, entry("one")))
		must3(q.Remove(ctx, e.ID, store.Taken, T0))
		if err := q.Drop(ctx, PaneA); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := q.Find(ctx, e.ID); !errors.Is(err, store.ErrNoEntry) {
			t.Fatalf("find after drop = %v", err)
		}
	})
}

func utcFinished(f store.Finished) store.Finished {
	f.QueuedAt, f.TypedAt, f.At = f.QueuedAt.UTC(), f.TypedAt.UTC(), f.At.UTC()
	return f
}

func marks(t *testing.T, f Factory) {
	ctx := context.Background()
	m := f(t, rules()).Marks
	if got := must(m.Get(ctx, PaneA)); !reflect.DeepEqual(got, core.Marks{}) {
		t.Fatalf("fresh marks = %+v", got)
	}
	want := core.Marks{LastTypedAt: T0, LastWakeAt: T0.Add(time.Second), ReleasedAt: T0.Add(time.Minute), NoticeMark: 7, StartedAt: T0.Add(time.Hour), TrustTried: "abc123", TurnEndedAt: T0.Add(2 * time.Hour), TurnStartedAt: T0.Add(90 * time.Minute)}
	if err := m.Update(ctx, PaneA, func(core.Marks) (core.Marks, error) { return want, nil }); err != nil {
		t.Fatal(err)
	}
	if got := must(m.Get(ctx, PaneA)); !reflect.DeepEqual(utcMarks(got), utcMarks(want)) {
		t.Fatalf("marks = %+v, want %+v", got, want)
	}
	if got := must(m.Get(ctx, PaneB)); !reflect.DeepEqual(got, core.Marks{}) {
		t.Fatalf("B saw A's marks: %+v", got)
	}
	if err := m.Drop(ctx, PaneA); err != nil {
		t.Fatal(err)
	}
	if got := must(m.Get(ctx, PaneA)); !reflect.DeepEqual(got, core.Marks{}) {
		t.Fatalf("marks after drop = %+v", got)
	}

	t.Run("update is a locked read-modify-write", func(t *testing.T) {
		m := f(t, rules()).Marks
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 5; j++ {
					if err := m.Update(ctx, PaneA, func(c core.Marks) (core.Marks, error) { c.NoticeMark++; return c, nil }); err != nil {
						t.Error(err)
					}
				}
			}()
		}
		wg.Wait()
		if got := must(m.Get(ctx, PaneA)); got.NoticeMark != 40 {
			t.Fatalf("lost updates: NoticeMark = %d, want 40", got.NoticeMark)
		}
	})

	t.Run("an error from update stores nothing and comes back as it is", func(t *testing.T) {
		m := f(t, rules()).Marks
		if err := m.Update(ctx, PaneA, func(core.Marks) (core.Marks, error) { return core.Marks{NoticeMark: 1}, nil }); err != nil {
			t.Fatal(err)
		}
		boom := errors.New("boom")
		if err := m.Update(ctx, PaneA, func(c core.Marks) (core.Marks, error) { c.NoticeMark = 9; return c, boom }); !errors.Is(err, boom) {
			t.Fatalf("%v", err)
		}
		if got := must(m.Get(ctx, PaneA)); got.NoticeMark != 1 {
			t.Fatalf("stored %+v", got)
		}
	})
}

func held(f store.HeldFor, host, id string) store.HeldMail {
	return store.HeldMail{
		ID: id, For: f, Host: host, Target: "worker", From: remote.Origin{Host: "here", Pane: PaneA.Pane, Label: "orch"},
		Subject: "s " + id, Body: "line one\nline two", HeldAt: T0, Attempts: 1, LastError: "unreachable",
	}
}

func utcHeld(ms []store.HeldMail) []store.HeldMail {
	out := make([]store.HeldMail, len(ms))
	for i, m := range ms {
		m.HeldAt, m.LastTry = m.HeldAt.UTC(), m.LastTry.UTC()
		out[i] = m
	}
	return out
}

func heldFor(t *testing.T, o store.Outbox, f store.HeldFor) []store.HeldMail {
	t.Helper()
	return utcHeld(must(o.Held(context.Background()))[f])
}

func outbox(t *testing.T, f Factory) {
	ctx := context.Background()
	o := f(t, rules()).Outbox
	if got := must(o.Held(ctx)); len(got) != 0 {
		t.Fatalf("fresh outbox = %+v", got)
	}
	mac, macID := store.ForName("mac"), store.ForID("h-mac")
	a1, c1, a2 := held(mac, "mac", "a1"), held(macID, "mac", "c1"), held(mac, "mac", "a2")
	for _, m := range []store.HeldMail{a1, c1, a2} {
		if err := o.Hold(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := heldFor(t, o, mac), utcHeld([]store.HeldMail{a1, a2}); !reflect.DeepEqual(got, want) {
		t.Fatalf("mac = %+v, want %+v", got, want)
	}
	if got, want := heldFor(t, o, macID), utcHeld([]store.HeldMail{c1}); !reflect.DeepEqual(got, want) {
		t.Fatalf("by id = %+v, want %+v", got, want)
	}

	if err := o.Hold(ctx, held(macID, "mini", "c2")); !errors.Is(err, store.ErrOutboxFull) {
		t.Fatalf("hold past the limit, counting mail held by id = %v", err)
	}

	a1.Attempts, a1.LastTry, a1.Unknown, a1.LastError, a1.Stall, a1.GaveUp = 2, T0.Add(time.Minute), true, "no reply", true, "mail_refused"
	if err := o.Update(ctx, a1); err != nil {
		t.Fatal(err)
	}
	if got := heldFor(t, o, mac); !reflect.DeepEqual(got[0], utcHeld([]store.HeldMail{a1})[0]) || got[1].ID != "a2" {
		t.Fatalf("after update = %+v", got)
	}
	if err := o.Update(ctx, held(mac, "mac", "c1")); !errors.Is(err, store.ErrNotHeld) {
		t.Fatalf("update of a message held in another file = %v", err)
	}

	if err := o.Remove(ctx, mac, "a1"); err != nil {
		t.Fatal(err)
	}
	if err := o.Remove(ctx, mac, "a1"); !errors.Is(err, store.ErrNotHeld) {
		t.Fatalf("second remove = %v", err)
	}
	if got := heldFor(t, o, mac); len(got) != 1 || got[0].ID != "a2" {
		t.Fatalf("after remove = %+v", got)
	}
	if err := o.Remove(ctx, mac, "a2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := must(o.Held(ctx))[mac]; ok {
		t.Fatal("a host with nothing held is still listed")
	}
	c2 := held(macID, "mini", "c2")
	if err := o.Hold(ctx, c2); err != nil {
		t.Fatalf("hold after removes freed room: %v", err)
	}
	if got, want := heldFor(t, o, macID), utcHeld([]store.HeldMail{c1, c2}); !reflect.DeepEqual(got, want) {
		t.Fatalf("by id, each with the name it was addressed by = %+v, want %+v", got, want)
	}
	if err := o.Remove(ctx, macID, "c1"); err != nil {
		t.Fatal(err)
	}
	if got := heldFor(t, o, macID); len(got) != 1 || got[0].Host != "mini" {
		t.Fatalf("after remove by id = %+v", got)
	}

	t.Run("holds at once all land, up to the limit", func(t *testing.T) {
		o := f(t, rules()).Outbox
		var wg sync.WaitGroup
		var ok, full atomic.Int32
		for i := range 5 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := o.Hold(ctx, held(store.ForName("mac"), "mac", string(rune('a'+i))))
				switch {
				case err == nil:
					ok.Add(1)
				case errors.Is(err, store.ErrOutboxFull):
					full.Add(1)
				default:
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if got := len(heldFor(t, o, store.ForName("mac"))); ok.Load() != 3 || full.Load() != 2 || got != 3 {
			t.Fatalf("%d held, %d refused, %d stored", ok.Load(), full.Load(), got)
		}
	})
}

func watcherInfo(t *testing.T, f Factory) {
	ctx := context.Background()
	w := f(t, rules()).WatcherInfo
	if _, err := w.Get(ctx); !errors.Is(err, store.ErrNoWatcherInfo) {
		t.Fatalf("get on an empty store = %v", err)
	}
	first := store.WatcherInfo{Version: "v1.2.3", PID: 41, ConfigFile: "/cfg/config.toml", HostName: "here"}
	if err := w.Put(ctx, first); err != nil {
		t.Fatal(err)
	}
	if got := must(w.Get(ctx)); got != first {
		t.Fatalf("get = %+v, want %+v", got, first)
	}
	second := store.WatcherInfo{Version: "v1.2.4", PID: 42}
	if err := w.Put(ctx, second); err != nil {
		t.Fatal(err)
	}
	if got := must(w.Get(ctx)); got != second {
		t.Fatalf("get after a second put = %+v, want %+v", got, second)
	}
}

func must3[A, B any](_ A, _ B, err error) {
	if err != nil {
		panic(err)
	}
}
