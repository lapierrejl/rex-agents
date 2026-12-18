package app

import (
	"context"

	"github.com/lapierrejl/rex-agents/internal/sshagent"
)

// SSHAgentCheck is an SSH agent answering on Socket, the SSH_AUTH_SOCK doctor
// runs with. An empty Socket checks nothing. OS picks the fix.
type SSHAgentCheck struct {
	Socket string
	Agent  sshagent.Answerer
	OS     string
}

func (c SSHAgentCheck) Run(ctx context.Context) []CheckResult {
	if c.Socket == "" {
		return nil
	}
	err := c.Agent.Answer(ctx, c.Socket)
	if err == nil {
		return []CheckResult{{Name: "ssh-agent", Status: CheckOK, Detail: "an SSH agent answers at " + c.Socket}}
	}
	fix := "in this terminal, run export SSH_AUTH_SOCK=$(systemctl --user show-environment | sed -n 's/^SSH_AUTH_SOCK=//p') (guide section 9)"
	if c.OS == "darwin" {
		fix = "in this terminal, run export SSH_AUTH_SOCK=$(launchctl getenv SSH_AUTH_SOCK) (guide section 9)"
	}
	return []CheckResult{{
		Name: "ssh-agent", Status: CheckFail,
		Detail: "SSH_AUTH_SOCK is " + c.Socket + ", and no SSH agent answers there: " + err.Error(),
		Fix:    fix,
	}}
}
