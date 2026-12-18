package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

// ClonesCheck warns of a host id two machines answer with, as after a disk
// or home-directory copy: each is then used by its name alone.
type ClonesCheck struct {
	Directory remote.Directory
}

func (c ClonesCheck) Run(ctx context.Context) []CheckResult {
	var out []CheckResult
	for _, m := range meetAll(ctx, c.Directory) {
		if m.Shared == "" {
			continue
		}
		name := m.Machine.Name
		if m.Machine.Self {
			name = "this machine"
		}
		out = append(out, CheckResult{
			Name: "clone " + name, Status: CheckWarn,
			Detail: name + " shares its host id " + m.Shared + " with another machine, so each is used by its name alone",
			Fix:    "on the machine that was copied, delete host-id in Rex's state directory, then restart Rex there",
		})
	}
	return out
}

// LabelsCheck warns of a label of rex's host list spelled as a name that
// means another machine here: this machine's host.name, or a [hosts] key.
type LabelsCheck struct {
	Directory remote.Directory
}

func (c LabelsCheck) Run(ctx context.Context) []CheckResult {
	var out []CheckResult
	for _, l := range c.Directory.Clashes(ctx) {
		out = append(out, CheckResult{
			Name: "label " + l, Status: CheckWarn,
			Detail: "the label " + l + " reaches another machine than " + l + " means here, so that machine is shown by its id",
			Fix:    "rename the label, in the Rex app where one runs",
		})
	}
	return out
}
