package cli

import (
	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/config"
)

func configCmd() *cobra.Command {
	cc := &cobra.Command{Use: "config", Short: "Show the configuration"}
	var defaults bool
	show := &cobra.Command{
		Use:   "show [--defaults]",
		Short: "Print the effective config, or the built-in defaults",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg := config.Defaults()
			if !defaults {
				var err error
				if cfg, err = config.Load(config.OSEnv()); err != nil {
					return err
				}
			}
			text, err := config.Render(cfg)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write([]byte(text))
			return err
		},
	}
	show.Flags().BoolVar(&defaults, "defaults", false, "print the built-in defaults")
	cc.AddCommand(show)
	return cc
}
