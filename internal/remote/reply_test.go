package remote_test

import (
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

func plainASCII(t *testing.T, line string) {
	t.Helper()
	for i := 0; i < len(line); i++ {
		if c := line[i]; c < 0x20 || c >= 0x7f {
			t.Fatalf("byte %d of the line is %#x:\n%q", i, c, line)
		}
	}
}

func TestReplyLineRoundTrip(t *testing.T) {
	for name, r := range map[string]remote.Reply{
		"plain":     {Exit: 0, Stdout: "queued 3\n", Stderr: ""},
		"control":   {Exit: 1, Stdout: "a\tb\r\n\x1b[1mbold\x1b[0m\x7f\x00", Stderr: `"quoted" \ back <&>`},
		"non-ASCII": {Exit: 0, Stdout: "café ✓ 😀\u2028", Stderr: "naïve"},
	} {
		t.Run(name, func(t *testing.T) {
			line := remote.EncodeReply(r, 1<<20)
			plainASCII(t, line)
			if !strings.HasPrefix(line, `{"rex_agents_reply":1,"exit":`) {
				t.Fatalf("line = %s", line)
			}
			got, ok := remote.DecodeReply(line)
			if !ok || got != r {
				t.Fatalf("got %+v %v, want %+v", got, ok, r)
			}
		})
	}
}

func TestReplyLineEscapesOutsideTheBasicPlaneAsSurrogates(t *testing.T) {
	line := remote.EncodeReply(remote.Reply{Stdout: "é😀"}, 100)
	if !strings.Contains(line, `"stdout":"\u00e9\ud83d\ude00"`) {
		t.Fatalf("line = %s", line)
	}
}

func TestReplyLineIsCutAtTheLimit(t *testing.T) {
	r := remote.Reply{Exit: 3, Stdout: "0123456789", Stderr: "éééé"}
	got, ok := remote.DecodeReply(remote.EncodeReply(r, 7))
	if !ok {
		t.Fatal("no reply")
	}
	want := remote.Reply{Exit: 3, Stdout: "0", Stderr: "ééé", Truncated: true}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if line := remote.EncodeReply(remote.Reply{Stdout: "0123"}, 4); strings.Contains(line, "truncated") {
		t.Fatalf("output at the limit is not cut: %s", line)
	}
}

func TestDecodeReplyFindsTheLineAmongOthers(t *testing.T) {
	line := remote.EncodeReply(remote.Reply{Exit: 5, Stdout: "x"}, 100)
	got, ok := remote.DecodeReply("Last login: today\n$ rex-agents receive\n" + line + "\n$ \n")
	if !ok || got.Exit != 5 || got.Stdout != "x" {
		t.Fatalf("got %+v %v", got, ok)
	}
	for _, out := range []string{
		"",
		"command not found\n",
		`{"rex_agents_reply":1,"exit":`,
		`{"rex_agents_reply":2,"exit":0,"stdout":"","stderr":""}`,
		`{"exit":0,"stdout":"","stderr":""}`,
	} {
		if r, ok := remote.DecodeReply(out); ok {
			t.Errorf("DecodeReply(%q) = %+v, want no reply", out, r)
		}
	}
}

func TestTryLaterReadsTheRefusalOfAnUnheardID(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply remote.Reply
		want  bool
	}{
		{"unheard id", remote.Reply{Exit: 1, Stderr: `rex-agents: receive: "" is not a host in [hosts] or in rex hosts list, so a reply could not reach it: no listed machine has answered here with its host id` + "\n"}, true},
		{"unknown for good", remote.Reply{Exit: 1, Stderr: `rex-agents: receive: "b" is not a host in [hosts] or in rex hosts list, so a reply could not reach it` + "\n"}, false},
		{"the words in a delivered message's output", remote.Reply{Stderr: "no listed machine has answered here with its host id"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := remote.TryLater(tc.reply); got != tc.want {
				t.Fatalf("%v, want %v", got, tc.want)
			}
		})
	}
}
