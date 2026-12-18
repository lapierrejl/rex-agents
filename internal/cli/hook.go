package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/hook"
)

// hookCmd never fails: a hook that exits non-zero can block the harness's turn.
func hookCmd(get getter) *cobra.Command {
	return &cobra.Command{
		Use:   "hook HARNESS EVENT",
		Short: "Turn marks and in-turn mail notice for a harness hook (reads the payload on stdin)",
		Long: "Records where the harness's turns start and end, so a pane whose turn ended while background work runs counts as at rest. " +
			"Prints the harness's add-context JSON when its pane has mail it has not been told about, " +
			"and nothing otherwise. Exits 0 always; does nothing when $REX_BLOCK is unset.",
		// A hook that fails can block the harness's turn: bad arguments and
		// unknown flags print nothing and exit 0 like everything else.
		Args:               cobra.ArbitraryArgs,
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		SilenceErrors:      true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 || os.Getenv("REX_BLOCK") == "" {
				return nil
			}
			d, err := get()
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "rex-agents hook:", err)
				return nil
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), d.Config.Timing.HookTimeout.Std())
			defer cancel()
			h := hook.Hook{Backend: d.Backend, Adapters: d.Adapters, Mail: d.Mail, Marks: d.Marks, Clock: d.Clock, Rules: d.Config.Rules(), PayloadBytes: d.Config.Limits.HookPayloadBytes, Names: d.Directory.Names}
			out, err := h.Run(ctx, args[0], args[1], cmd.InOrStdin())
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "rex-agents hook:", err)
				return nil
			}
			if len(out) > 0 {
				fmt.Fprintln(cmd.OutOrStdout(), string(out))
			}
			return nil
		},
	}
}
