package core_test

import (
	"testing"

	"github.com/lapierrejl/rex-agents/internal/core"
)

func TestSenderName(t *testing.T) {
	r := rules()
	r.WakeNameLen = 6
	for _, tc := range []struct{ label, host, want string }{
		{"orch", "", "orch"},
		{"or ch!", "", "orch"},
		{"orch", "mac", "orch@mac"},
		{"orchestrator", "macbook-pro", "orches@macboo"},
		{"o@r", "m c", "or@mc"},
		{"", "mac", "@mac"},
	} {
		if got := core.SenderName(tc.label, tc.host, "", r); got != tc.want {
			t.Errorf("SenderName(%q, %q) = %q, want %q", tc.label, tc.host, got, tc.want)
		}
	}
}

func TestSenderNameKeepsAHostThatIsItsIDWhole(t *testing.T) {
	r := rules()
	r.WakeNameLen = 6
	const id = "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"
	if got := core.SenderName("orchestrator", id, id, r); got != "orches@"+id {
		t.Fatalf("%q", got)
	}
	if got := core.SenderName("orch", "macbook-pro", id, r); got != "orch@macboo" {
		t.Fatalf("%q: a name is cut as before", got)
	}
}

func TestShownByAsksNamesOnlyForMailKnownByID(t *testing.T) {
	asked := 0
	names := func(ids []string) map[string]string {
		asked++
		return map[string]string{"h-b": "studio"}
	}
	local := core.MailSummary{Unread: []core.MailItem{{ID: 1, Sender: "orch"}, {ID: 2, Sender: "w", Host: "mac"}}}
	if got := local.ShownBy(names); asked != 0 || got.Unread[1].Host != "mac" {
		t.Fatalf("asked %d: %+v", asked, got)
	}
	far := core.MailSummary{Unread: []core.MailItem{{ID: 1, Sender: "orch", Host: "work", HostID: "h-b"}, {ID: 2, Sender: "w", Host: "c", HostID: "h-c"}}}
	got := far.ShownBy(names)
	if asked != 1 || got.Unread[0].Host != "studio" || got.Unread[1].Host != "c" || far.Unread[0].Host != "work" {
		t.Fatalf("asked %d: %+v", asked, got)
	}
}

func TestSplitHost(t *testing.T) {
	for _, tc := range []struct {
		q, pane, host string
		ok            bool
	}{
		{"worker", "worker", "", false},
		{"worker@mac", "worker", "mac", true},
		{"a@b@mac", "a@b", "mac", true},
		{"@mac", "", "mac", true},
		{"worker@", "worker@", "", false},
	} {
		pane, host, ok := core.SplitHost(tc.q)
		if pane != tc.pane || host != tc.host || ok != tc.ok {
			t.Errorf("SplitHost(%q) = %q, %q, %v; want %q, %q, %v", tc.q, pane, host, ok, tc.pane, tc.host, tc.ok)
		}
	}
}
