package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/lapierrejl/rex-agents/internal/app"
	sshfake "github.com/lapierrejl/rex-agents/internal/sshagent/fake"
)

func TestSSHAgentCheckAnswering(t *testing.T) {
	got := app.SSHAgentCheck{Socket: "/s/agent.sock", Agent: &sshfake.Answerer{}, OS: "linux"}.Run(context.Background())
	want := []app.CheckResult{{Name: "ssh-agent", Status: app.CheckOK, Detail: "an SSH agent answers at /s/agent.sock"}}
	if !slices.Equal(got, want) {
		t.Errorf("answering = %+v", got)
	}
}

func TestSSHAgentCheckNotAnsweringNamesTheFixForTheOS(t *testing.T) {
	for goos, fix := range map[string]string{
		"darwin": "in this terminal, run export SSH_AUTH_SOCK=$(launchctl getenv SSH_AUTH_SOCK) (guide section 9)",
		"linux":  "in this terminal, run export SSH_AUTH_SOCK=$(systemctl --user show-environment | sed -n 's/^SSH_AUTH_SOCK=//p') (guide section 9)",
	} {
		t.Run(goos, func(t *testing.T) {
			agent := &sshfake.Answerer{Err: errors.New("dial unix /s/agent.sock: connect: no such file or directory")}
			got := app.SSHAgentCheck{Socket: "/s/agent.sock", Agent: agent, OS: goos}.Run(context.Background())
			want := []app.CheckResult{{
				Name: "ssh-agent", Status: app.CheckFail,
				Detail: "SSH_AUTH_SOCK is /s/agent.sock, and no SSH agent answers there: dial unix /s/agent.sock: connect: no such file or directory",
				Fix:    fix,
			}}
			if !slices.Equal(got, want) {
				t.Errorf("not answering = %+v", got)
			}
		})
	}
}

func TestSSHAgentCheckWithNoSocketChecksNothing(t *testing.T) {
	if got := (app.SSHAgentCheck{Agent: &sshfake.Answerer{}, OS: "linux"}).Run(context.Background()); got != nil {
		t.Errorf("no socket = %+v", got)
	}
}

func TestDoctorFailsWhenItsSSHAgentDoesNotAnswer(t *testing.T) {
	d := healthy(t).doctor()
	machine := d.Machine
	agent := &sshfake.Answerer{Err: errors.New("connection refused")}
	d.Machine = func() (app.DoctorMachine, error) {
		m, err := machine()
		m.SSHAgent = agent
		m.Getenv = func(k string) string {
			if k == "SSH_AUTH_SOCK" {
				return "/s/agent.sock"
			}
			return ""
		}
		return m, err
	}
	r := run(t, d)
	if r.Outcome != app.DoctorFailed {
		t.Fatalf("outcome %s: %+v", r.Outcome, r.Results)
	}
}
