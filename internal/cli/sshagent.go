package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

func forwardSSHAgentCmd(get getter) *cobra.Command {
	var pane, agent string
	c := &cobra.Command{
		Use:   "forward-ssh-agent --host HOST [-w PANE] [--agent PATH]",
		Short: "Let a session on another machine use this machine's SSH agent until stopped",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			host, _ := cmd.Flags().GetString("host")
			req := app.ForwardRequest{Host: host, Pane: pane, Agent: agent, Stdin: cmd.InOrStdin(), Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr()}
			code, err := d.ForwardSSHAgent.Run(cmd.Context(), req, func(to, session string) {
				fmt.Fprintf(cmd.ErrOrStderr(), "rex-agents: session %s on %s can use this machine's SSH agent until this stops (Ctrl-C)\n", oneLine(session), oneLine(to))
			})
			switch {
			case errors.Is(err, remote.ErrReservedHost):
				return &ExitError{ExitFailed, fmt.Sprintf("--host %s: %s; name another machine", host, app.ReservedMessage(host))}
			case errors.Is(err, remote.ErrThisMachine):
				return &ExitError{ExitFailed, "forward-ssh-agent needs --host, another machine"}
			case errors.Is(err, remote.ErrUnknownHost):
				return unknownHost(host)
			case err != nil:
				return &ExitError{ExitFailed, err.Error()}
			case code != 0:
				return &ExitError{Code: code}
			}
			return nil
		},
	}
	c.Flags().StringVarP(&pane, "window", "w", "", "a pane on HOST whose session gets the agent (default: the session rex-agents uses there)")
	c.Flags().StringVar(&agent, "agent", "", "forward the agent on socket PATH instead of the one SSH_AUTH_SOCK names")
	hostFlagVar(c)
	_ = c.MarkFlagRequired("host")
	return c
}

// startLending is the run of a start-agent that lends the SSH agent: the
// start's result is printed as the other machine would have, then a line on
// what was lent.
func (d Deps) startLending(cmd *cobra.Command, args []string) send {
	return func(to remote.Dest, _ string, from remote.Origin) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), d.Config.Remote.Timeout.Std()+d.Config.Timing.StartTimeout.Std())
		defer cancel()
		out, err := d.LendingStart.Start(ctx, to, from, func(set map[string]string) []string { return forwardArgv(cmd, args, "", set) })
		if err != nil {
			return remoteErr(remote.Classify(cmd.Context(), ctx, to.Name, err))
		}
		reply := out.Reply
		if out.Start != nil {
			var b bytes.Buffer
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				_ = printJSON(&b, *out.Start)
			} else {
				printStart(&b, *out.Start)
			}
			reply.Stdout = b.String()
		}
		if err := printReply(cmd, to.Name, reply); err != nil || out.Lent == nil {
			return err
		}
		fmt.Fprintln(cmd.ErrOrStderr(), "rex-agents:", oneLine(lentLine(to.Name, out.Start.Session, *out.Lent)))
		return nil
	}
}

func lentLine(host, session string, l app.Lent) string {
	switch l.Outcome {
	case app.Lending:
		return fmt.Sprintf("started forwarding the SSH agent to %s in a pane of tab %s; close that pane to stop it", host, l.Where)
	case app.AlreadyLent:
		return fmt.Sprintf("SSH agent already forwarded to session %s on %s", session, host)
	}
	return fmt.Sprintf("SSH agent not forwarded: %v; run by hand: %s", l.Err, strings.Join(l.Command, " "))
}
