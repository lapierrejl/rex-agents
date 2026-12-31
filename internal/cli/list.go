package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
)

func listAgentsCmd(get getter) *cobra.Command {
	var all, allHosts bool
	c := &cobra.Command{
		Use:   "list-agents [--all] [--host HOST | --all-hosts] [--json]",
		Short: "List agents with their state",
		Long: `Lists panes whose reported app has an adapter. --all adds every other pane that
reports a status.

--all-hosts adds the agents of every other machine, read through that machine's Rex
alone: it needs no rex-agents there. A machine that does not answer within
remote.list_timeout is reported and the rest are listed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			if allHosts && cmd.Flags().Changed("host") {
				return &ExitError{ExitFailed, "--all-hosts lists every machine: leave --host out"}
			}
			host, err := d.hostFlag(cmd)
			if err != nil {
				return err
			}
			if !host.Self {
				return d.forwardTo(cmd, host, d.oneCall(cmd, args, 0))
			}
			which := app.Agents
			if all {
				which = app.Reporting
			}
			if allHosts {
				return d.listEverywhere(cmd, which)
			}
			rows, err := d.lister().List(cmd.Context(), which)
			if err != nil {
				return err
			}
			return printAgents(cmd, rows)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "include panes with no adapter")
	c.Flags().BoolVar(&allHosts, "all-hosts", false, "add every other machine's agents, read through its Rex alone")
	hostFlagVar(c)
	jsonFlag(c)
	return c
}

func (d Deps) lister() app.Lister {
	return app.Lister{Backend: d.Backend, Adapters: d.Adapters, Rules: d.Config.Rules(), Counts: app.StoreCounts{Queue: d.Queue, Mail: d.Mail}}
}

// listEverywhere prints this machine's agents and every other machine's,
// each unreachable machine reported on stderr.
func (d Deps) listEverywhere(cmd *cobra.Command, which app.Which) error {
	rows, unreachable, err := app.Everywhere{Config: d.Config, Directory: d.Directory, Servers: d.Servers, Local: d.lister()}.List(cmd.Context(), which)
	for _, u := range unreachable {
		fmt.Fprintf(cmd.ErrOrStderr(), "rex-agents: %s: %s\n", oneLine(u.Host), oneLine(u.Error))
	}
	if err != nil {
		return err
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(cmd.OutOrStdout(), map[string]any{"agents": rows, "unreachable": unreachable})
	}
	return printRows(cmd, append(agentHeader, "HOST"), rows, func(r app.AgentRow) []string { return append(agentCells(r), hostOf(r)) })
}

func printAgents(cmd *cobra.Command, rows []app.AgentRow) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(cmd.OutOrStdout(), map[string]any{"agents": rows})
	}
	return printRows(cmd, agentHeader, rows, agentCells)
}

var agentHeader = []string{"PANE", "LABEL", "HARNESS", "STATE", "TAB"}

func agentCells(r app.AgentRow) []string {
	return []string{backend.ShortID(r.Pane), r.Label, r.Harness, r.State, r.Tab}
}

func printRows(cmd *cobra.Command, header []string, rows []app.AgentRow, cells func(app.AgentRow) []string) error {
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, r := range rows {
		row := cells(r)
		for i := range row {
			row[i] = oneLine(row[i])
		}
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	return tw.Flush()
}

func hostOf(r app.AgentRow) string {
	if r.Host == "" {
		return backend.LocalHost
	}
	return r.Host
}
