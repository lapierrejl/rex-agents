package outbox_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

var (
	bg     = context.Background()
	sender = backend.PaneRef{Host: backend.LocalHost, Pane: "block:orch"}
	// worker is the pane on mac that the mail is for.
	worker = backend.PaneRef{Host: backend.LocalHost, Pane: "block:worker"}
	// macHost is mac as this machine finds it.
	macHost = remote.Dest{Name: "mac", Server: "mac.example"}
	down    = &remote.UnreachableError{Err: &remote.NoReplyError{Host: "mac", Status: 1, Stderr: "connection refused"}}
)

// mac is the other machine: a Peer in front of its mailbox, which stores a
// message as receive does, so a repeated id is stored once by the real rule.
type mac struct {
	mu    sync.Mutex
	box   *memory.Mail
	calls int
	// before fails a call before anything is stored; after stores, then fails.
	before, after error
	refuse        bool
	// later refuses with receive's text for an id it has not heard yet.
	later bool
	// downFrom, when set, makes the call with that number and later ones fail
	// as before does.
	downFrom int
	// to is the host the last call was for.
	to remote.Dest
}

func (m *mac) Call(ctx context.Context, to remote.Dest, from remote.Origin, argv []string) (remote.Reply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.to = to
	if m.before != nil {
		return remote.Reply{}, m.before
	}
	if m.downFrom > 0 && m.calls >= m.downFrom {
		return remote.Reply{}, down
	}
	if m.refuse {
		return remote.Reply{Exit: 1, Stderr: "rex-agents: undeliverable: the pane is closed\n"}, nil
	}
	if m.later {
		return remote.Reply{Exit: 1, Stderr: `rex-agents: receive: "" is not a host in [hosts] or in rex hosts list, so a reply could not reach it: no listed machine has answered here with its host id` + "\n"}, nil
	}
	subject := strings.TrimPrefix(argv[1], "--subject=")
	_, err := m.box.Send(ctx, worker, store.Message{
		From:    store.Sender{Pane: backend.PaneRef{Host: from.Host, Pane: from.Pane}, Label: from.Label},
		Subject: subject, Body: argv[len(argv)-1], OriginID: from.MessageID,
	})
	if err != nil {
		return remote.Reply{}, err
	}
	if m.after != nil {
		return remote.Reply{}, m.after
	}
	return remote.Reply{Stdout: "sent\n"}, nil
}

func (m *mac) set(f func(*mac)) { m.mu.Lock(); f(m); m.mu.Unlock() }

func (m *mac) n() int { m.mu.Lock(); defer m.mu.Unlock(); return m.calls }

func (m *mac) subjects(t *testing.T) []string {
	t.Helper()
	msgs, err := m.box.Unread(bg, worker)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, msg := range msgs {
		out = append(out, msg.Subject)
	}
	return out
}

type rig struct {
	t        *testing.T
	o        *outbox.Outbox
	mac      *mac
	clock    *clock.Fake
	mail     *memory.Mail // this machine's mailboxes
	be       *fake.Fake
	events   []outbox.Event
	machines *machines
}

// machines finds names as remote.Directory does over mac, except those in
// named, and host ids where places puts them; an id not in places is unheard.
type machines struct {
	remote.Directory
	named  map[string]remote.Dest
	lost   map[string]error
	places map[string]remote.Whereabouts
}

func (m *machines) HostNamed(ctx context.Context, name string) (remote.Dest, bool, error) {
	if err, ok := m.lost[name]; ok {
		return remote.Dest{}, false, err
	}
	if d, ok := m.named[name]; ok {
		return d, true, nil
	}
	return m.Directory.HostNamed(ctx, name)
}

func (m *machines) Whereabouts(_ context.Context, id string) (remote.Whereabouts, error) {
	if w, ok := m.places[id]; ok {
		return w, nil
	}
	return remote.Whereabouts{Place: remote.Unheard}, nil
}

// macByID is mac as this machine finds it by its host id, h-mac.
var macByID = remote.Dest{Name: "mac", Server: "mac.example.ts.net", ID: "h-mac", Check: remote.CheckID}

// macFound is where h-mac is when mac answers with it.
var macFound = remote.Whereabouts{Place: remote.Found, Machine: remote.Machine{
	ID: "h-mac", Name: "mac", Routes: []remote.Entry{{Host: config.Host{Name: "mac", Server: "mac.example.ts.net"}}},
}}

func newRig(t *testing.T) *rig {
	cfg := config.Defaults()
	cfg.Host.Name = "linux"
	cfg.Hosts = map[string]config.Host{"mac": {Server: "mac.example.ts.net"}}
	r := &rig{t: t, mac: &mac{box: memory.NewMail()}, clock: clock.NewFake(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)),
		mail: memory.NewMail(), be: fake.New()}
	r.be.AddPane(sender, "orch", 1)
	o := outbox.FromConfig(cfg)
	r.machines = &machines{Directory: remote.Directory{Config: cfg, Hosts: r.mac, Routes: &remote.MemoryRoutes{}}, places: map[string]remote.Whereabouts{}}
	o.Store, o.Peer, o.Machines, o.Clock, o.Mail, o.Backend = memory.NewOutbox(cfg.Rules()), r.mac, r.machines, r.clock, r.mail, r.be
	o.Audit = func(_ context.Context, e outbox.Event) { r.events = append(r.events, e) }
	r.o = &o
	return r
}

func (r *rig) send(subject string) outbox.Outcome {
	r.t.Helper()
	out, err := r.o.Send(bg, macHost, store.HeldMail{
		ID: "id-" + subject, Target: "worker", Subject: subject, Body: "body of " + subject,
		From: remote.Origin{Host: "linux", Pane: sender.Pane, Label: "orch"},
	})
	if err != nil || out.Err != nil {
		r.t.Fatalf("send: %v %v", err, out.Err)
	}
	return out
}

var macByName = store.ForName("mac")

func (r *rig) round() bool {
	r.t.Helper()
	res, err := r.o.Round(bg, macByName)
	if err != nil {
		r.t.Fatal(err)
	}
	return res.Outcome == outbox.Answered
}

func (r *rig) held() []store.HeldMail {
	r.t.Helper()
	return r.heldIn(macByName)
}

func (r *rig) heldIn(f store.HeldFor) []store.HeldMail {
	r.t.Helper()
	all, err := r.o.Store.Held(bg)
	if err != nil {
		r.t.Fatal(err)
	}
	return all[f]
}

// sendTo sends a message with subject to to.
func (r *rig) sendTo(to remote.Dest, subject string) outbox.Outcome {
	r.t.Helper()
	out, err := r.o.Send(bg, to, store.HeldMail{
		ID: "id-" + subject, Target: "worker", Subject: subject, Body: "body of " + subject,
		From: remote.Origin{Host: "linux", Pane: sender.Pane, Label: "orch"},
	})
	if err != nil || out.Err != nil {
		r.t.Fatalf("send: %v %v", err, out.Err)
	}
	return out
}

func (r *rig) actions() []string {
	var out []string
	for _, e := range r.events {
		out = append(out, e.Action)
	}
	return out
}

// notices are the undelivered mails the sender got.
func (r *rig) notices() []store.Message {
	r.t.Helper()
	msgs, err := r.mail.Unread(bg, sender)
	if err != nil {
		r.t.Fatal(err)
	}
	return msgs
}

func TestHeldMailIsDeliveredOnceWhenThePeerAnswers(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	if out := r.send("DONE"); !out.Held || !out.Until.Equal(r.clock.Now().Add(72*time.Hour)) {
		t.Fatalf("%+v", out)
	}
	if r.round() {
		t.Fatal("a round with the host down was answered")
	}
	if h := r.held(); len(h) != 1 || h[0].Attempts != 2 || h[0].Unknown {
		t.Fatalf("held %+v", h)
	}
	r.mac.set(func(m *mac) { m.before = nil })
	if !r.round() {
		t.Fatal("a round with the host up was not answered")
	}
	if got := r.mac.subjects(t); !slices.Equal(got, []string{"DONE"}) {
		t.Fatalf("mac's mailbox: %q", got)
	}
	if h := r.held(); len(h) != 0 {
		t.Fatalf("still held %+v", h)
	}
	r.round()
	if n := r.mac.n(); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}
	if got := r.actions(); !slices.Equal(got, []string{outbox.ActionHeld, outbox.ActionDelivered}) {
		t.Fatalf("audit %q", got)
	}
	if n := r.notices(); len(n) != 0 {
		t.Fatalf("a delivered message sent a notice: %+v", n)
	}
}

func TestAnUnknownOutcomeThatWasStoredIsDeliveredOnce(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.after = remote.ErrUnknownOutcome })
	r.send("DONE")
	if h := r.held(); len(h) != 1 || !h[0].Unknown {
		t.Fatalf("held %+v", h)
	}
	r.mac.set(func(m *mac) { m.after = nil })
	if !r.round() {
		t.Fatal("not answered")
	}
	if got := r.mac.subjects(t); !slices.Equal(got, []string{"DONE"}) {
		t.Fatalf("mac's mailbox: %q", got)
	}
	if h := r.held(); len(h) != 0 {
		t.Fatalf("still held %+v", h)
	}
}

func TestARefusalIsNotRetriedAndTellsTheSender(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.send("DONE")
	r.mac.set(func(m *mac) { m.before, m.refuse = nil, true })
	if !r.round() {
		t.Fatal("a refusal is an answer")
	}
	r.round()
	if n := r.mac.n(); n != 2 {
		t.Fatalf("%d calls, want 2: one to hold, one refused", n)
	}
	if h := r.held(); len(h) != 0 {
		t.Fatalf("still held %+v", h)
	}
	notices := r.notices()
	if len(notices) != 1 {
		t.Fatalf("%d notices", len(notices))
	}
	n := notices[0]
	if n.Subject != "undelivered: DONE" || n.From.Pane != (backend.PaneRef{Host: "mac", Pane: "worker"}) || n.From.Label != "worker" ||
		!strings.Contains(n.Body, "exit 1: rex-agents: undeliverable: the pane is closed") || !strings.HasSuffix(n.Body, "body of DONE") {
		t.Fatalf("notice %+v", n)
	}
	if got := r.actions(); !slices.Equal(got, []string{outbox.ActionHeld, outbox.ActionRefused}) {
		t.Fatalf("audit %q", got)
	}
}

func TestMailHeldPastItsKeepIsDroppedWithoutACall(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = remote.ErrUnknownOutcome })
	r.send("DONE")
	r.clock.Advance(72*time.Hour + time.Second)
	r.mac.set(func(m *mac) { m.before = nil })
	if res, err := r.o.Round(bg, macByName); res.Outcome == outbox.Answered || res.Left != 0 || err != nil {
		t.Fatalf("%+v, %v: want no call and nothing left", res, err)
	}
	r.round()
	if n := r.mac.n(); n != 1 {
		t.Fatalf("%d calls, want only the first", n)
	}
	notices := r.notices()
	if len(notices) != 1 || !strings.Contains(notices[0].Body, "held longer than limits.outbox_keep (72h0m0s)") ||
		!strings.Contains(notices[0].Body, "It may have been delivered") {
		t.Fatalf("notices %+v", notices)
	}
	if got := r.actions(); !slices.Equal(got, []string{outbox.ActionHeld, outbox.ActionDropped}) {
		t.Fatalf("audit %q", got)
	}
}

func TestHeldMailArrivesInOrder(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.send("one")
	r.mac.set(func(m *mac) { m.before = nil })
	r.send("two")
	r.send("three")
	if n := r.mac.n(); n != 1 {
		t.Fatalf("%d calls: a send made while mail was held called the host", n)
	}
	r.round()
	if got := r.mac.subjects(t); !slices.Equal(got, []string{"one", "two", "three"}) {
		t.Fatalf("mac's mailbox: %q", got)
	}
}

func TestARoundStopsAtTheFirstMessageNotAnswered(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.send("one")
	r.send("two")
	r.round()
	if n := r.mac.n(); n != 2 {
		t.Fatalf("%d calls, want 2: the send and one in the round", n)
	}
	if h := r.held(); len(h) != 2 || h[0].Attempts != 2 || h[1].Attempts != 0 {
		t.Fatalf("held %+v", h)
	}
}

func TestNobodyIsToldWhenNoPaneSentItOrTheSenderIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		stall bool
		gone  bool
	}{"stall mail": {stall: true}, "sender gone": {gone: true}} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.mac.set(func(m *mac) { m.before = down })
			if _, err := r.o.Send(bg, macHost, store.HeldMail{ID: "x", Target: "worker", Subject: "s", Stall: tc.stall,
				From: remote.Origin{Host: "linux", Pane: sender.Pane}}); err != nil {
				t.Fatal(err)
			}
			if tc.gone {
				if err := r.be.ClosePane(bg, sender); err != nil {
					t.Fatal(err)
				}
			}
			r.mac.set(func(m *mac) { m.before, m.refuse = nil, true })
			r.round()
			if n := r.notices(); len(n) != 0 {
				t.Fatalf("notices %+v", n)
			}
			if got := r.actions(); !slices.Equal(got, []string{outbox.ActionHeld, outbox.ActionRefused}) {
				t.Fatalf("audit %q", got)
			}
		})
	}
}

func TestTheNoticeFitsTheMailLimits(t *testing.T) {
	cfg := config.Defaults()
	r := cfg.Rules()
	m := store.HeldMail{Host: "mac", Target: "worker", Subject: strings.Repeat("s", r.MailSubjectBytes),
		Body: strings.Repeat("é", r.MailBodyBytes), LastError: "boom"}
	subject, body := outbox.Notice(m, "refused", r)
	if len(subject) > r.MailSubjectBytes || len(body) > r.MailBodyBytes || !strings.HasPrefix(subject, "undelivered: sss") {
		t.Fatalf("subject %d bytes, body %d bytes", len(subject), len(body))
	}
	if !strings.HasPrefix(body, "Your message to worker@mac was not delivered: refused.\n") || strings.ContainsRune(body, '�') {
		t.Fatalf("body %q", body[:200])
	}
}

func TestTheFirstSendGoesToTheHostItWasGivenThoughNoNameFindsIt(t *testing.T) {
	r := newRig(t)
	byID := remote.Dest{Name: "h-mac", Server: "mac.example.ts.net", ID: "h-mac", Check: remote.CheckID}
	out, err := r.o.Send(bg, byID, store.HeldMail{ID: "x", Target: "worker", Subject: "s"})
	if err != nil || out.Err != nil || out.Held || r.mac.to.ID != "h-mac" {
		t.Fatalf("%+v %v, called %+v", out, err, r.mac.to)
	}
}

func TestMailHeldForAMachineWithAnIDIsDeliveredByThatID(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	if out := r.sendTo(macByID, "s"); !out.Held || out.For != store.ForID("h-mac") {
		t.Fatalf("%+v", out)
	}
	r.mac.set(func(m *mac) { m.before = nil })
	r.machines.places["h-mac"] = macFound
	res, err := r.o.Round(bg, store.ForID("h-mac"))
	if err != nil || res != (outbox.RoundResult{Left: 0, Outcome: outbox.Answered}) || r.mac.to.ID != "h-mac" {
		t.Fatalf("%+v, %v; called %+v", res, err, r.mac.to)
	}
	if got := r.actions(); !slices.Equal(got, []string{outbox.ActionHeld, outbox.ActionDelivered}) {
		t.Fatalf("audit %q", got)
	}
}

func TestMailHeldUnderANameGoesBeforeMailForTheSameMachineByID(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.send("one")
	r.machines.named = map[string]remote.Dest{"mac": macByID}
	r.machines.places["h-mac"] = macFound
	r.mac.set(func(m *mac) { m.before = nil })
	if out := r.sendTo(macByID, "two"); !out.Held || r.mac.n() != 1 {
		t.Fatalf("%+v after %d calls: want it held behind the named mail, with no call", out, r.mac.n())
	}
	byID := store.ForID("h-mac")
	if res, err := r.o.Round(bg, byID); err != nil || res != (outbox.RoundResult{Left: 1, Outcome: outbox.Waited}) || r.mac.n() != 1 {
		t.Fatalf("%+v, %v after %d calls: want a round that waits", res, err, r.mac.n())
	}
	if !r.round() {
		t.Fatal("the named mail was not delivered")
	}
	if res, err := r.o.Round(bg, byID); err != nil || res.Outcome != outbox.Answered {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := r.mac.subjects(t); !slices.Equal(got, []string{"one", "two"}) {
		t.Fatalf("delivered %q", got)
	}
}

func TestMailByNameWithNoKeptIDGoesBehindMailHeldByIDForThatName(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.sendTo(macByID, "first")
	if out := r.send("second"); !out.Held {
		t.Fatalf("%+v", out)
	}
	r.mac.set(func(m *mac) { m.before = nil })
	r.machines.places["h-mac"] = macFound
	for _, f := range []store.HeldFor{store.ForName("mac"), store.ForID("h-mac")} {
		if _, err := r.o.Round(bg, f); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if got := r.mac.subjects(t); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("delivered %q", got)
	}
}

func TestMailByNameGoesBehindTheMachineItsNameWasLastHeldFor(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	old := macByID
	old.ID = "h-old"
	r.sendTo(old, "for the old mac")
	r.clock.Advance(time.Minute)
	r.sendTo(macByID, "for the new mac")
	r.send("by name")
	if got := r.heldIn(store.ForID("h-mac")); len(got) != 2 || got[1].Subject != "by name" {
		t.Fatalf("held for h-mac: %+v", got)
	}
}

func TestMailHeldByIDGoesAsWhereTheMachineIsSays(t *testing.T) {
	for name, tc := range map[string]struct {
		place    remote.Whereabouts
		res      outbox.RoundResult
		actions  []string
		calledAs string
	}{
		"unheard is kept": {remote.Whereabouts{Place: remote.Unheard},
			outbox.RoundResult{Left: 1, Outcome: outbox.Unanswered}, []string{outbox.ActionHeld}, ""},
		"absent is given up": {remote.Whereabouts{Place: remote.Absent},
			outbox.RoundResult{Left: 0, Outcome: outbox.Unanswered}, []string{outbox.ActionHeld, outbox.ActionRefused}, ""},
		"shared goes by the name it was addressed by": {remote.Whereabouts{Place: remote.Shared},
			outbox.RoundResult{Left: 0, Outcome: outbox.Answered}, []string{outbox.ActionHeld, outbox.ActionDelivered}, "mac"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.mac.set(func(m *mac) { m.before = down })
			r.sendTo(macByID, "s")
			r.mac.set(func(m *mac) { m.before = nil })
			r.machines.places["h-mac"] = tc.place
			res, err := r.o.Round(bg, store.ForID("h-mac"))
			if err != nil || res != tc.res {
				t.Fatalf("%+v, %v", res, err)
			}
			if got := r.actions(); !slices.Equal(got, tc.actions) {
				t.Fatalf("audit %q", got)
			}
			if held := r.heldIn(store.ForID("h-mac")); tc.res.Left == 1 && (len(held) != 1 || held[0].Attempts != 1) {
				t.Fatalf("a round that called nothing recorded an attempt: %+v", held)
			}
			if n := r.notices(); slices.Contains(tc.actions, outbox.ActionRefused) && (len(n) != 1 || n[0].From.HostID != "h-mac") {
				t.Fatalf("notices %+v", n)
			}
			if calls := r.mac.n(); tc.calledAs == "" && calls != 1 || tc.calledAs != "" && (calls != 2 || r.mac.to.Name != tc.calledAs || r.mac.to.Check == remote.CheckID) {
				t.Fatalf("%d calls, last to %+v", calls, r.mac.to)
			}
		})
	}
}

func TestAnyOtherPeerErrorIsReturnedNotHeld(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = errors.New("not a peer error") })
	out, err := r.o.Send(bg, macHost, store.HeldMail{ID: "x", Target: "worker", Subject: "s"})
	if err != nil || out.Err == nil || out.Held {
		t.Fatalf("%+v %v", out, err)
	}
}

// flakyMail fails the next fail sends, as a mailbox does while its store is
// unwritable.
type flakyMail struct {
	*memory.Mail
	fail int
}

func (f *flakyMail) Send(ctx context.Context, to backend.PaneRef, m store.Message) (uint64, error) {
	if f.fail > 0 {
		f.fail--
		return 0, errors.New("disk full")
	}
	return f.Mail.Send(ctx, to, m)
}

func TestANoticeThatFailsIsSentByALaterRoundWithoutCallingAgain(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.send("DONE")
	r.o.Mail = &flakyMail{Mail: r.mail, fail: 1}
	r.mac.set(func(m *mac) { m.before, m.refuse = nil, true })
	res, err := r.o.Round(bg, macByName)
	answered, left := res.Outcome == outbox.Answered, res.Left
	if !answered || left != 1 || err == nil {
		t.Fatalf("answered %v, %d left, err %v: want answered, one left, and the notice's error", answered, left, err)
	}
	if h := r.held(); len(h) != 1 {
		t.Fatalf("held %+v: the message must wait for its notice", h)
	}
	if n := r.notices(); len(n) != 0 {
		t.Fatalf("notices %+v", n)
	}
	r.round()
	if n := r.mac.n(); n != 2 {
		t.Fatalf("%d calls, want 2: a refusal is not sent again", n)
	}
	if n := r.notices(); len(n) != 1 || n[0].Subject != "undelivered: DONE" {
		t.Fatalf("notices %+v", n)
	}
	if h := r.held(); len(h) != 0 {
		t.Fatalf("still held %+v", h)
	}
	if got := r.actions(); !slices.Equal(got, []string{outbox.ActionHeld, outbox.ActionRefused}) {
		t.Fatalf("audit %q", got)
	}
}

func TestARoundThatDeliversThenLosesTheHostCountsAsAnswered(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.send("one")
	r.send("two")
	r.mac.set(func(m *mac) { m.before, m.downFrom = nil, 3 }) // call 2 delivers "one", call 3 fails
	res, err := r.o.Round(bg, macByName)
	answered, left := res.Outcome == outbox.Answered, res.Left
	if !answered || left != 1 || err != nil {
		t.Fatalf("answered %v, %d left, %v", answered, left, err)
	}
	if got := r.mac.subjects(t); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("mac's mailbox: %q", got)
	}
}

// ctxMail refuses a send on an ended context, as the file store's lock does.
type ctxMail struct{ *memory.Mail }

func (c ctxMail) Send(ctx context.Context, to backend.PaneRef, m store.Message) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return c.Mail.Send(ctx, to, m)
}

func TestAStoppingWatcherStillSendsTheNoticeForWhatItGivesUp(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.send("DONE")
	r.o.Mail = ctxMail{r.mail}
	r.clock.Advance(72*time.Hour + time.Second)
	stopped, cancel := context.WithCancel(bg)
	cancel()
	if res, err := r.o.Round(stopped, macByName); res.Left != 0 || err != nil {
		t.Fatalf("%+v, %v", res, err)
	}
	if n := r.notices(); len(n) != 1 {
		t.Fatalf("notices %+v", n)
	}
}

func (m *mac) Listed(context.Context) ([]remote.ListedHost, error) { return nil, nil }

func (m *mac) Identify(context.Context, string) (backend.ServerID, error) {
	return backend.ServerID{}, nil
}

func TestMailHeldForThisMachinesOwnIDIsGivenUp(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.before = down })
	r.sendTo(macByID, "s")
	r.machines.places["h-mac"] = remote.Whereabouts{Place: remote.Found, Machine: remote.Machine{ID: "h-mac", Self: true}}
	res, err := r.o.Round(bg, store.ForID("h-mac"))
	if err != nil || res.Left != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := r.actions(); !slices.Equal(got, []string{outbox.ActionHeld, outbox.ActionRefused}) {
		t.Fatalf("audit %q", got)
	}
}

func TestMailRefusedUntilTheOtherMachineHearsThisOnesIDIsKeptAndTriedAgain(t *testing.T) {
	r := newRig(t)
	r.mac.set(func(m *mac) { m.later = true })
	if out := r.send("one"); !out.Held {
		t.Fatalf("not held: %+v", out)
	}
	if answered := r.round(); answered {
		t.Fatal("a round the other machine asked to try again later counted as answered")
	}
	if held := r.held(); len(held) != 1 || held[0].Attempts != 2 || !strings.Contains(held[0].LastError, "no listed machine has answered here") {
		t.Fatalf("held %+v", held)
	}
	r.mac.set(func(m *mac) { m.later = false })
	if !r.round() || len(r.held()) != 0 || !slices.Equal(r.mac.subjects(t), []string{"one"}) {
		t.Fatalf("held %+v, delivered %q", r.held(), r.mac.subjects(t))
	}
}

func TestMailHeldUnderANameThatNamesNoMachineNowIsGivenUpAndHoldsUpNoOtherMail(t *testing.T) {
	for name, lost := range map[string]error{
		"shared":  &remote.SharedIDError{ID: "h-old"},
		"changed": &remote.ChangedError{Name: "h-old"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.mac.set(func(m *mac) { m.before = down })
			r.sendTo(remote.Dest{Name: "h-old", Server: "mac.example.ts.net"}, "named")
			r.sendTo(macByID, "by-id")
			r.mac.set(func(m *mac) { m.before = nil })
			r.machines.lost = map[string]error{"h-old": lost}
			r.machines.places["h-mac"] = macFound
			if res, err := r.o.Round(bg, store.ForID("h-mac")); err != nil || res.Outcome != outbox.Answered || res.Left != 0 {
				t.Fatalf("the by-id round: %+v, %v", res, err)
			}
			res, err := r.o.Round(bg, store.ForName("h-old"))
			if err != nil || res.Left != 0 {
				t.Fatalf("the named round: %+v, %v", res, err)
			}
			if n := r.notices(); len(n) != 1 || !strings.Contains(n[0].Body, lost.Error()) {
				t.Fatalf("notices %+v", n)
			}
		})
	}
}
