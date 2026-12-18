package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// RexCheck is the Rex server answering.
type RexCheck struct {
	Backend backend.Backend
}

func (c RexCheck) Run(ctx context.Context) []CheckResult {
	if err := c.Backend.Ping(ctx); err != nil {
		return []CheckResult{{
			Name: "rex", Status: CheckFail, Detail: "the Rex server does not answer: " + err.Error(),
			Fix: "start the Rex server; rex ls checks it (guide section 2, Prerequisites)",
		}}
	}
	return []CheckResult{{Name: "rex", Status: CheckOK, Detail: "the Rex server answers"}}
}
