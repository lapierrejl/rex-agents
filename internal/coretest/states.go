// Package coretest names the state strings the default config uses, for tests.
package coretest

import "github.com/lapierrejl/rex-agents/internal/core"

const (
	Idle    core.State = "idle"
	Working core.State = "working"
	Done    core.State = "done"
	Blocked core.State = "blocked"
	Error   core.State = "error"
)
