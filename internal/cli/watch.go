package cli

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

func watchCmd(get getter) *cobra.Command {
	return &cobra.Command{
		Use:   "watch",
		Short: "Run the watcher (the service runs this; not for hand use)",
		Long:  "Types queued prompts and mail wake lines into agents at rest. Runs until stopped, and waits for Rex when it is not there.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return d.Watcher.Run(ctx)
		},
	}
}
