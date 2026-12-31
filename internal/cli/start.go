package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

func startAgentCmd(get getter) *cobra.Command {
	var o startFlags
	c := &cobra.Command{
		Use:   "start-agent HARNESS --name NAME --cwd PATH [--session S] [--host HOST] [--json] [-- FLAGS]",
		Short: "Start an agent in a pane of the agents tab and wait until it is ready",
		Long: `Starts HARNESS in a new pane labelled NAME, in the tab named by layout.agents_tab
of the caller's session, without taking focus, and waits up to timing.start_timeout
for it to be ready. A login screen is reported, never answered. A trust screen is
answered only when the agent's dialogs.trust is "accept" in the config; otherwise it
is reported and nothing is typed into it.

Flags after -- replace the harness's configured flags; with no -- the configured
flags are used, and with neither the harness starts with none.`,
		Args: cobra.MinimumNArgs(1),
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		d, err := get()
		if err != nil {
			return err
		}
		return d.startAgent(cmd, args, o)
	}
	c.Flags().StringVar(&o.name, "name", "", "label for the pane, for example the task")
	c.Flags().StringVar(&o.cwd, "cwd", "", "working directory for the agent")
	c.Flags().StringVar(&o.session, "session", "", "session to start in (default: the caller's)")
	hostFlagVar(c)
	c.Flags().Bool("forward-ssh-agent", false, "with --host, lend HOST this machine's SSH agent from a tab in this session (default: true for a host in ssh_agent.hosts)")
	_ = c.MarkFlagRequired("name")
	_ = c.MarkFlagRequired("cwd")
	jsonFlag(c)
	return c
}

// startFlags are start-agent's own flags.
type startFlags struct {
	name, cwd, session string
}

// startAgent runs start-agent here, or on the machine --host names.
func (d Deps) startAgent(cmd *cobra.Command, args []string, o startFlags) error {
	line, err := app.ParseStartLine(args, cmd.ArgsLenAtDash())
	if err != nil {
		return &ExitError{ExitFailed, err.Error()}
	}
	host, err := d.hostFlag(cmd)
	if err != nil {
		return err
	}
	route, err := app.RouteStart(host, o.session, lendFlag(cmd),
		func() bool { return d.destination().ListedForSSHAgent(cmd.Context(), host) },
		func() ([]string, error) {
			labels, err := app.SessionLabels{Servers: d.Servers, Directory: d.Directory}.On(cmd.Context(), host)
			for i := range labels {
				labels[i] = oneLine(labels[i])
			}
			return labels, err
		})
	if err != nil {
		return &ExitError{ExitFailed, err.Error()}
	}
	if route != app.StartHere {
		return d.startElsewhere(cmd, args, host, route)
	}
	return d.startHere(cmd, line, o)
}

// lendFlag is --forward-ssh-agent as given.
func lendFlag(cmd *cobra.Command) app.LendFlag {
	if !cmd.Flags().Changed("forward-ssh-agent") {
		return app.LendUnset
	}
	if on, _ := cmd.Flags().GetBool("forward-ssh-agent"); on {
		return app.LendOn
	}
	return app.LendOff
}

func (d Deps) startElsewhere(cmd *cobra.Command, args []string, host remote.Machine, route app.StartRoute) error {
	s := d.oneCall(cmd, args, d.Config.Timing.StartTimeout.Std())
	if route == app.StartLend {
		s = d.startLending(cmd, args)
	}
	return d.forwardTo(cmd, host, s)
}

func (d Deps) startHere(cmd *cobra.Command, line app.StartLine, o startFlags) error {
	d.ensureWatcher(cmd)
	res, err := d.starter().Start(cmd.Context(), app.StartRequest{
		Harness: line.Harness, Name: o.name, Cwd: o.cwd, Session: o.session, Flags: line.Flags,
	})
	if err != nil {
		return startErr(err)
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		err = printJSON(cmd.OutOrStdout(), res)
	} else {
		printStart(cmd.OutOrStdout(), res)
	}
	if err == nil && !res.Ready() {
		err = &ExitError{Code: ExitFailed}
	}
	return err
}

func printStart(w io.Writer, r app.StartResult) {
	fmt.Fprintf(w, "%s: %s in pane %s (%s)\n", r.Outcome, r.Harness, r.Pane, r.Name)
	fmt.Fprintf(w, "argv: %s\n", strings.Join(r.Argv, " "))
	switch r.Outcome {
	case app.OutcomeTrustPrompt:
		fmt.Fprintln(w, "the folder trust dialog is waiting; nothing was typed into it (set dialogs.trust = \"accept\" for this agent to have it accepted)")
	case app.OutcomeNotLoggedIn:
		fmt.Fprintln(w, "the agent is not logged in")
	}
}

// startErr gives the refusals a person can act on an exit status of 1 and
// a message; anything else is returned as it is.
func startErr(err error) error {
	var unknown *app.UnknownHarnessError
	switch {
	case errors.As(err, &unknown):
		return &ExitError{ExitFailed, err.Error()}
	case errors.Is(err, app.ErrNotInPane):
		return &ExitError{ExitFailed, "not in a Rex pane: pass --session"}
	}
	return err
}

func (d Deps) starter() app.Starter {
	return app.Starter{
		Backend: d.Backend, Adapters: d.Adapters, Clock: d.Clock, Dialogs: d.Dialogs,
		Tab: d.Config.Layout.AgentsTab, Timeout: d.Config.Timing.StartTimeout.Std(), Poll: d.Config.Timing.Poll.Std(),
		Environ: d.Environ,
	}
}
