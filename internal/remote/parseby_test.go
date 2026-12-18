package remote

import (
	"strings"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/core"
)

func TestParseBy(t *testing.T) {
	for _, tc := range []struct {
		q, self string
		want    core.Target
	}{
		{"worker", "linuxbox", core.Target{Query: "worker"}},
		{"worker@mac", "linuxbox", core.Target{Host: "mac", Query: "worker"}},
		{"worker@linuxbox", "linuxbox", core.Target{Query: "worker"}},
		{"worker@MAC", "linuxbox", core.Target{Host: "mac", Query: "worker"}},
		{"worker@LinuxBox", "linuxbox", core.Target{Query: "worker"}},
		{"worker@elsewhere", "linuxbox", core.Target{Query: "worker@elsewhere", Unknown: "elsewhere"}},
		{"a@b@mac", "linuxbox", core.Target{Host: "mac", Query: "a@b"}},
		{"a@mac@other", "linuxbox", core.Target{Query: "a@mac@other", Unknown: "other"}},
		{"block:01a2-b3@box", "linuxbox", core.Target{Host: "box", Query: "block:01a2-b3"}},
		{"worker@mac", "", core.Target{Host: "mac", Query: "worker"}},
		{"worker@", "", core.Target{Query: "worker@"}},
	} {
		host := "mac"
		if strings.HasSuffix(tc.q, "@box") {
			host = "box"
		}
		if got := parseBy(tc.q, tc.self, host); got != tc.want {
			t.Errorf("parseBy(%q, %q) = %+v, want %+v", tc.q, tc.self, got, tc.want)
		}
	}
}
