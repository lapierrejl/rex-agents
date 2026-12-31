package cli

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
)

func respondCmd(get getter) *cobra.Command {
	var promptID string
	c := &cobra.Command{
		Use:   "respond -w PANE OPTION --prompt ID [--rex-only] [--json]",
		Short: "Choose an option of the prompt a blocked agent is waiting on",
		Long: `Presses the keys that choose OPTION, a number from peek-prompt, but only if the
pane is still on the prompt peek-prompt showed: --prompt is the id it printed. The
pane is read again first, and nothing is pressed if it shows no recognised prompt,
a different one, or has no such option.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			n, err := strconv.Atoi(args[0])
			if err != nil {
				return &ExitError{ExitFailed, fmt.Sprintf("OPTION must be a number, got %q", args[0])}
			}
			loc, done, err := d.pane(cmd, args)
			if done || err != nil {
				return err
			}
			ref := loc.Ref
			rs := app.Responder{Backend: loc.Backend, Adapters: d.Adapters, Rules: d.Config.Rules(), Dialogs: d.Dialogs, Reader: loc.Reader}
			p, chosen, err := rs.Respond(cmd.Context(), ref, promptID, n)
			if refusal := (*app.Refusal)(nil); errors.As(err, &refusal) {
				return &ExitError{ExitFailed, "nothing was pressed: " + oneLine(refusal.Error())}
			}
			if err != nil {
				return goneErr(err)
			}
			out := map[string]any{"pane": ref.Pane, "prompt": p.ID, "option": chosen}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(cmd.OutOrStdout(), out)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "pressed option %d: %s\n", n, oneLine(chosen.Label))
			return err
		},
	}
	paneFlag(c)
	rexOnlyFlag(c)
	jsonFlag(c)
	c.Flags().StringVar(&promptID, "prompt", "", "the prompt id peek-prompt printed")
	_ = c.MarkFlagRequired("prompt")
	return c
}
