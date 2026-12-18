package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
)

func TestAdmitTable(t *testing.T) {
	c := Claim{Name: "b", ID: "h-b"}
	var other *OtherSenderError
	cases := []struct {
		name   string
		id     idAnswer
		known  nameAnswer
		want   verdict
		wantIs error
		wantAs any
	}{
		{"no id, listed", idNotGiven, nameListed, byName, nil, nil},
		{"no id, our own name", idNotGiven, nameOwn, 0, ErrOwnHost, nil},
		{"no id, not listed", idNotGiven, nameNotListed, 0, ErrUnknownHost, nil},
		{"one listed machine's id, whatever the name", idOfListed, nameOwn, byID, nil, nil},
		{"one listed machine's id, name not listed", idOfListed, nameNotListed, byID, nil, nil},
		{"our id, listed name", idOurs, nameListed, byName, nil, nil},
		{"our id, not listed", idOurs, nameNotListed, 0, ErrIDOurs, nil},
		{"shared id, listed name", idShared, nameListed, byName, nil, nil},
		{"shared id, name with another id", idShared, nameOtherID, byName, nil, nil},
		{"shared id, name reaches this server", idShared, nameHere, 0, ErrSenderHere, nil},
		{"shared id, our own name", idShared, nameOwn, 0, ErrOwnHost, nil},
		{"shared id, not listed", idShared, nameNotListed, 0, ErrIDShared, nil},
		{"id unheard, name's id unread", idUnheard, nameListed, byName, nil, nil},
		{"id unheard, name has another id", idUnheard, nameOtherID, 0, nil, &other},
		{"id unheard, not listed", idUnheard, nameNotListed, 0, ErrIDUnread, nil},
		{"id absent, name has another id", idAbsent, nameOtherID, 0, nil, &other},
		{"id absent, name listed", idAbsent, nameListed, byName, nil, nil},
		{"id absent, not listed", idAbsent, nameNotListed, 0, ErrUnknownHost, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := admit(c, tc.id, tc.known)
			switch {
			case tc.wantIs != nil:
				if !errors.Is(err, tc.wantIs) {
					t.Fatalf("got %v, %v; want %v", got, err, tc.wantIs)
				}
			case tc.wantAs != nil:
				if !errors.As(err, &other) || other.Name != "b" {
					t.Fatalf("got %v, %v; want an OtherSenderError for b", got, err)
				}
			case err != nil || got != tc.want:
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
			if again := tc.id == idUnheard && tc.known == nameNotListed; errors.Is(err, ErrIDUnread) != again {
				t.Fatalf("%v: a refusal to try again later only for an unheard id with no listed name", err)
			}
		})
	}
}

func TestASenderIsKnownByItsIDUnderAnyLabel(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "work"}}, map[string]backend.ServerID{"": id("h-me", "i0"), "work": id("h-b", "i1")})
	// It calls itself by this machine's own name, which its id makes no matter.
	m, err := r.dir.Sender(context.Background(), Claim{Name: "me", ID: "h-b"})
	if err != nil || m.ID != "h-b" || m.Name != "work" {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestASenderWithNoIDIsLookedUpByNameAlone(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}}, map[string]backend.ServerID{"": id("h-me", "i0"), "b": id("h-b", "i1")})
	m, err := r.dir.Sender(context.Background(), Claim{Name: "B"})
	if err != nil || m.ID != "" || m.Name != "B" {
		t.Fatalf("%+v %v", m, err)
	}
	if got := r.fake.Identified(); len(got) != 0 {
		t.Fatalf("asked %v: a sender that gives no id costs no read", got)
	}
}

func TestASenderWhoseNameIsAnotherMachineHereIsRefused(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}}, map[string]backend.ServerID{"": id("h-me", "i0"), "b": id("h-other", "i1")})
	_, err := r.dir.Sender(context.Background(), Claim{Name: "b", ID: "h-b"})
	var other *OtherSenderError
	if !errors.As(err, &other) || other.Name != "b" {
		t.Fatalf("%v", err)
	}
}

func TestASenderThatCannotBeReadIsLetInByItsName(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}}, map[string]backend.ServerID{"": id("h-me", "i0")})
	m, err := r.dir.Sender(context.Background(), Claim{Name: "b", ID: "h-b"})
	if err != nil || m.ID != "" || m.Name != "b" {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestASenderWithOurIDIsKnownByItsNameButNotAsThisServer(t *testing.T) {
	ids := map[string]backend.ServerID{"": id("h-me", "i0"), "clone": id("h-me", "i1"), "loop": id("h-me", "i0")}
	r := newRig(nil, []ListedHost{{Label: "clone"}, {Label: "loop"}}, ids)
	m, err := r.dir.Sender(context.Background(), Claim{Name: "clone", ID: "h-me"})
	if err != nil || m.ID != "" || m.Name != "clone" {
		t.Fatalf("clone: %+v %v", m, err)
	}
	if _, err := r.dir.Sender(context.Background(), Claim{Name: "loop", ID: "h-me"}); !errors.Is(err, ErrSenderHere) {
		t.Fatalf("loop: %v", err)
	}
	if _, err := r.dir.Sender(context.Background(), Claim{Name: "gone", ID: "h-me"}); !errors.Is(err, ErrIDOurs) || errors.Is(err, ErrIDShared) {
		t.Fatalf("gone: %v", err)
	}
}

func TestASenderGivingOurIDIsKnownByItsName(t *testing.T) {
	r := newRig(nil, []ListedHost{{Label: "b"}}, map[string]backend.ServerID{"": id("h-me", "i0"), "b": id("h-b", "i1")})
	m, err := r.dir.Sender(context.Background(), Claim{Name: "b", ID: "h-me"})
	if err != nil || m.ID != "" || m.Name != "b" {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestSameSender(t *testing.T) {
	cases := []struct {
		name         string
		stored, sent SentBy
		want         bool
	}{
		{"both ids, equal", SentBy{"b", "b", "h-b"}, SentBy{"work", "b", "h-b"}, true},
		{"both ids, differ under one name", SentBy{"b", "b", "h-b"}, SentBy{"b", "b", "h-c"}, false},
		{"stored by name, sent's name here", SentBy{"Work", "", ""}, SentBy{"work", "b", "h-b"}, true},
		{"stored by name, the name sent claimed", SentBy{"b", "", ""}, SentBy{"work", "B", "h-b"}, true},
		{"stored by id, sent by the name stored as claimed", SentBy{"wm", "mac", "h-mac"}, SentBy{"mac", "mac", ""}, true},
		{"stored by id, sent by name, both claims kept", SentBy{"wm", "mac", "h-mac"}, SentBy{"m2", "MAC", ""}, true},
		{"stored by name, another machine", SentBy{"c", "c", ""}, SentBy{"work", "b", "h-b"}, false},
		{"no claim kept, names differ", SentBy{"c", "", ""}, SentBy{"work", "", ""}, false},
	}
	for _, tc := range cases {
		if got := SameSender(tc.stored, tc.sent); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}

func TestASenderCheckedWhileTheHostListIsUnreadableForgetsNoListedMachine(t *testing.T) {
	ctx := context.Background()
	hosts := map[string]config.Host{"box": {Server: "box.example"}}
	ids := map[string]backend.ServerID{"": id("h-me", "i0"), "box.example": id("h-box", "i1"), "work": id("h-work", "i2")}
	r := newRig(hosts, []ListedHost{{Label: "work", Endpoints: []string{"w"}}}, ids)
	if m, _, err := r.dir.Machine(ctx, "work"); err != nil || m.ID != "h-work" {
		t.Fatalf("%+v %v", m, err)
	}
	r.fake.LabelsErr = errors.New("rex is down")
	if _, err := r.dir.Sender(ctx, Claim{Name: "box", ID: "h-box"}); err != nil {
		t.Fatalf("%v", err)
	}
	r.fake.LabelsErr = nil
	before := len(r.fake.Identified())
	if m, _, err := r.dir.Machine(ctx, "work"); err != nil || m.ID != "h-work" {
		t.Fatalf("%+v %v", m, err)
	}
	if got := r.fake.Identified()[before:]; len(got) != 0 {
		t.Fatalf("asked %v: work was forgotten while the host list could not be read", got)
	}
}
