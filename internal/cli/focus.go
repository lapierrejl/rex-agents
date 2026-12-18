package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
)

func focusPaneCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "focus-pane -w PANE [--show [--front SERVER]]",
		Short: "Make a pane the focused one of its session",
		Long: "Focuses the pane through Rex alone, here or with -w PANE@HOST on HOST, which needs no rex-agents. " +
			"It does not make the Rex app show that session, unless --show is given: then the Rex app on this machine " +
			"is asked to switch to the pane's session and tab; the app allows that only with Remote Control on in its " +
			"settings. Once the pane is found, focusing it and having the app switch to it take at most timing.show_timeout. --front is for a Rex action: it names the server of the session in front " +
			"by its instance id, and when that is the pane's server nothing is asked and the tab is printed as JSON " +
			"for the action to select itself.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			return d.focusPane(cmd)
		},
	}
	paneFlag(c)
	c.Flags().Bool("show", false, "also ask the Rex app on this machine to show the pane's session and tab")
	c.Flags().String("front", "", "with --show, from a Rex action: the server of the session in front")
	return c
}

// focusPane focuses the pane -w names, and with --show has the Rex app switch
// to it; for a Rex action (--front) it prints the tab for the action to select.
func (d Deps) focusPane(cmd *cobra.Command) error {
	show, _ := cmd.Flags().GetBool("show")
	front, _ := cmd.Flags().GetString("front")
	asAction := cmd.Flags().Changed("front")
	if asAction && !show {
		return &ExitError{ExitFailed, "--front needs --show"}
	}
	f := app.GoTo{Locator: d.locator(), Timeout: d.Config.Timing.ShowTimeout.Std()}
	if asAction {
		selects, err := f.SelectOrShow(cmd.Context(), window(cmd), front)
		if err != nil {
			return &ExitError{ExitFailed, err.Error()}
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
			Select *app.Selection `json:"select,omitempty"`
		}{selects})
	}
	focus := f.Focus
	if show {
		focus = f.Show
	}
	ref, err := focus(cmd.Context(), window(cmd))
	if err != nil {
		return &ExitError{ExitFailed, err.Error()}
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "focused %s\n", ref.Pane)
	return err
}
