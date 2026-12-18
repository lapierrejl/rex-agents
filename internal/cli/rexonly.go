package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
)

func rexOnlyFlag(c *cobra.Command) {
	c.Flags().Bool("rex-only", false, "with -w PANE@HOST, use HOST's Rex alone: it needs no rex-agents there")
}

func (d Deps) locator() app.Locator {
	return app.Locator{Servers: d.Servers, Destination: d.destination(), Local: d.Backend, Adapters: d.Adapters}
}

func window(cmd *cobra.Command) string {
	q, _ := cmd.Flags().GetString("window")
	return q
}

// pane finds the pane -w names for a command that takes --rex-only: a pane
// on another machine is forwarded the command, or with --rex-only read
// through that machine's Rex alone. done is true when there is nothing more
// to do: the command ran on the other machine, or locating the pane failed.
func (d Deps) pane(cmd *cobra.Command, args []string) (l app.Located, done bool, err error) {
	if rexOnly, _ := cmd.Flags().GetBool("rex-only"); rexOnly {
		l, err = d.rexOnly(cmd)
		return l, err != nil, err
	}
	l, err = d.locator().Resolve(cmd.Context(), window(cmd))
	switch {
	case err != nil:
		return l, true, &ExitError{ExitFailed, err.Error()}
	case l.Route == app.PaneForward:
		return l, true, d.forward(cmd, l.To, l.Query, d.oneCall(cmd, args, 0))
	}
	return l, false, nil
}

// rexOnly is the pane -w names on another machine, read through its Rex alone.
func (d Deps) rexOnly(cmd *cobra.Command) (app.Located, error) {
	l, err := d.locator().RexOnly(cmd.Context(), window(cmd))
	var here *app.HereError
	switch {
	case errors.As(err, &here):
		return l, &ExitError{ExitFailed, "--rex-only needs PANE@HOST" + d.destination().Hint(here.Target)}
	case err != nil:
		return l, &ExitError{ExitFailed, err.Error()}
	}
	return l, nil
}
