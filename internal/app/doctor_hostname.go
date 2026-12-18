package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/config"
)

// HostNameCheck reports host.name, which only another machine running
// rex-agents 0.6.0 or older needs, to know this one by.
type HostNameCheck struct {
	Config config.Config
}

func (c HostNameCheck) Run(context.Context) []CheckResult {
	const name = "host-name"
	if n := c.Config.Host.Name; n != "" {
		return []CheckResult{{Name: name, Status: CheckOK, Detail: "host.name is " + n}}
	}
	return []CheckResult{{Name: name, Status: CheckOK,
		Detail: "host.name is not set; a machine running rex-agents 0.6.0 or older needs it, set to its label for this machine"}}
}
