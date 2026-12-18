package remote_test

import (
	"testing"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

func TestSenderRefused(t *testing.T) {
	const refusal = "rex-agents: receive: \"here\" is not a host in [hosts] or in rex hosts list, so a reply could not reach it\n"
	for _, tc := range []struct {
		name  string
		reply remote.Reply
		want  bool
	}{
		{"the refusal", remote.Reply{Exit: 1, Stderr: refusal}, true},
		{"the text with exit 0", remote.Reply{Exit: 0, Stderr: refusal}, false},
		{"another refusal", remote.Reply{Exit: 1, Stderr: "rex-agents: receive: this machine has no host.name\n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := remote.SenderRefused(tc.reply); got != tc.want {
				t.Fatalf("SenderRefused(%+v) = %v, want %v", tc.reply, got, tc.want)
			}
		})
	}
}
