// Package version reads this binary's version from its build info.
package version

import "runtime/debug"

// String is this binary's main-module version, as go version -m reports it.
func String() string { return FromBuildInfo(debug.ReadBuildInfo()) }

// FromBuildInfo is bi's main-module version, or "unknown" when the build
// carries none.
func FromBuildInfo(bi *debug.BuildInfo, ok bool) string {
	if !ok || bi == nil || bi.Main.Version == "" {
		return "unknown"
	}
	return bi.Main.Version
}
