package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
)

func capturePaneCmd(get getter) *cobra.Command {
	var lines int
	c := &cobra.Command{
		Use:   "capture-pane -w PANE [--lines N]",
		Short: "Print a pane's current screen as plain text",
		Long:  "Prints the rows the pane shows now. --lines N prints the last N lines of its scrollback and screen instead.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			ref, done, err := d.viaWindow(cmd, d.oneCall(cmd, args, 0))
			if done {
				return err
			}
			var s backend.Screen
			if lines > 0 {
				s, err = d.Backend.Scrollback(cmd.Context(), ref)
				s = s.Tail(lines)
			} else {
				s, err = d.Backend.Capture(cmd.Context(), ref)
			}
			if err != nil {
				return goneErr(err)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), strings.TrimRight(eachLine(s.Text(), oneLine), "\n "))
			return err
		},
	}
	paneFlag(c)
	c.Flags().IntVar(&lines, "lines", 0, "the last N lines of scrollback and screen")
	return c
}

func closeWindowCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "close-window -w PANE",
		Short: "Close an agent's pane and drop what is kept for it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			ref, done, err := d.viaWindow(cmd, d.oneCall(cmd, args, 0))
			if done {
				return err
			}
			if err := app.ClosePane(cmd.Context(), d.Backend, ref, d.OnClosed); err != nil {
				return goneErr(err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "closed %s\n", ref.Pane)
			return err
		},
	}
	paneFlag(c)
	return c
}
