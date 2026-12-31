package cli

import (
	"cmp"
	"fmt"
	"text/tabwriter"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/spf13/cobra"
)

func outboxCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "outbox",
		Short: "Mail held for another machine that could not be reached",
	}
	c.AddCommand(outboxLsCmd(get))
	return c
}

func outboxLsCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "ls [--json]",
		Short: "List held mail per destination machine, oldest first; runs on this machine only",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			rows, err := app.HeldRows(cmd.Context(), d.Outbox.Store)
			if err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(cmd.OutOrStdout(), map[string]any{"messages": rows})
			}
			if len(rows) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "nothing held")
				return err
			}
			now := d.Clock.Now()
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "HOST\tHOST ID\tID\tTARGET\tHELD\tATTEMPTS\tSUBJECT\tLAST ERROR")
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", oneLine(r.Host), cmp.Or(oneLine(r.HostID), "-"), r.ID, oneLine(r.Target), ago(now.Sub(r.HeldAt)), r.Attempts,
					clip(oneLine(r.Subject), 40), clip(oneLine(r.LastError), 60))
			}
			return tw.Flush()
		},
	}
	jsonFlag(c)
	return c
}
