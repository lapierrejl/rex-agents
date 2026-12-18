package version

import (
	"runtime/debug"
	"testing"
)

func TestFromBuildInfo(t *testing.T) {
	info := func(v string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Path: "example.com/m", Version: v}}
	}
	for _, c := range []struct {
		name string
		bi   *debug.BuildInfo
		ok   bool
		want string
	}{
		{"release", info("v0.4.3"), true, "v0.4.3"},
		{"development build", info("v0.4.4-0.20261216142511-073bf81515b2+dirty"), true, "v0.4.4-0.20261216142511-073bf81515b2+dirty"},
		{"missing build info", nil, false, "unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := FromBuildInfo(c.bi, c.ok); got != c.want {
				t.Errorf("FromBuildInfo = %q, want %q", got, c.want)
			}
		})
	}
}
