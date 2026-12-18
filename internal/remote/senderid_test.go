package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

func TestSenderIDGivesEveryCallThisMachinesID(t *testing.T) {
	f := &Fake{IDs: map[string]backend.ServerID{"": id("h-me", "i0")}}
	reply, err := SenderID{Next: f, Hosts: f}.Call(context.Background(), Dest{Name: "b"}, Origin{Host: "me"}, []string{"list-agents"})
	if err != nil || reply.Exit != 0 {
		t.Fatalf("%+v %v", reply, err)
	}
	if calls := f.Calls(); len(calls) != 1 || calls[0].From.ID != "h-me" {
		t.Fatalf("%+v", calls)
	}
}

// v060Refusal is what rex-agents v0.6.0 prints for `receive --from-id`,
// recorded from that release's build.
const v060Refusal = `{"rex_agents_reply":1,"exit":1,"stdout":"","stderr":"rex-agents: receive: unknown flag: --from-id\n"}`

func TestSenderIDResendsOnceWithoutItToAnOlderReceive(t *testing.T) {
	refused, ok := DecodeReply(v060Refusal)
	if !ok {
		t.Fatal("the recorded reply does not decode")
	}
	f := &Fake{IDs: map[string]backend.ServerID{"": id("h-me", "i0")}}
	f.Answer = func(c Call) (Reply, error) {
		if c.From.ID != "" {
			return refused, nil
		}
		return Reply{Stdout: "ran\n"}, nil
	}
	from := Origin{Host: "me", Pane: "block:p", MessageID: "m1"}
	reply, err := SenderID{Next: f, Hosts: f}.Call(context.Background(), Dest{Name: "b"}, from, []string{"send-agent-message"})
	if err != nil || reply.Stdout != "ran\n" {
		t.Fatalf("%+v %v", reply, err)
	}
	calls := f.Calls()
	if len(calls) != 2 || calls[1].From != from {
		t.Fatalf("want the same call again without the id, got %+v", calls)
	}
}

func TestSenderIDDoesNotResendAnotherRefusal(t *testing.T) {
	f := &Fake{IDs: map[string]backend.ServerID{"": id("h-me", "i0")}}
	f.Answer = func(Call) (Reply, error) {
		return Reply{Exit: ExitFailed, Stderr: "rex-agents: queue: unknown flag: --from-id\n"}, nil
	}
	if _, err := (SenderID{Next: f, Hosts: f}).Call(context.Background(), Dest{Name: "b"}, Origin{Host: "me"}, []string{"queue"}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.Calls()); n != 1 {
		t.Fatalf("%d calls: only receive's own refusal says nothing ran", n)
	}
}

func TestSenderIDWithNoIDCallsOnceByItsName(t *testing.T) {
	f := &Fake{}
	f.Answer = func(Call) (Reply, error) { r, _ := DecodeReply(v060Refusal); return r, nil }
	if _, err := (SenderID{Next: f, Hosts: f}).Call(context.Background(), Dest{Name: "b"}, Origin{Host: "me"}, []string{"list-agents"}); err != nil {
		t.Fatal(err)
	}
	if calls := f.Calls(); len(calls) != 1 || calls[0].From.ID != "" {
		t.Fatalf("%+v", calls)
	}
}

func TestSenderIDWithNoNameDoesNotResendToAnOlderReceive(t *testing.T) {
	f := &Fake{IDs: map[string]backend.ServerID{"": id("h-me", "i0")}}
	f.Answer = func(Call) (Reply, error) { r, _ := DecodeReply(v060Refusal); return r, nil }
	_, err := SenderID{Next: f, Hosts: f}.Call(context.Background(), Dest{Name: "b"}, Origin{}, []string{"list-agents"})
	var needsName *NeedsNameError
	if !errors.As(err, &needsName) || needsName.Host != "b" {
		t.Fatalf("%v", err)
	}
	if n := len(f.Calls()); n != 1 {
		t.Fatalf("%d calls: without a name the resend would be refused too", n)
	}
}

func TestSenderIDMakesNoCallWhileItsOwnIDCannotBeRead(t *testing.T) {
	for _, name := range []string{"me", ""} {
		f := &Fake{NoAnswer: map[string]error{"": errors.New("rex server status: connection refused")}}
		_, err := SenderID{Next: f, Hosts: f}.Call(context.Background(), Dest{Name: "b"}, Origin{Host: name}, []string{"list-agents"})
		if !errors.Is(err, ErrUnreachable) || len(f.Calls()) != 0 {
			t.Fatalf("host.name %q: %v, %d calls", name, err, len(f.Calls()))
		}
	}
}

func TestSenderIDWithNoIDAndNoNameMakesNoCall(t *testing.T) {
	f := &Fake{}
	_, err := SenderID{Next: f, Hosts: f}.Call(context.Background(), Dest{Name: "b"}, Origin{}, []string{"list-agents"})
	if !errors.Is(err, ErrNoIdentity) || len(f.Calls()) != 0 {
		t.Fatalf("%v, %d calls", err, len(f.Calls()))
	}
}
