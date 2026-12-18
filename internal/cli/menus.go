package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func menusCmd(get getter, script string) *cobra.Command {
	c := &cobra.Command{Use: "menus", Short: "Agent menus in Rex's command palette"}
	c.AddCommand(&cobra.Command{
		Use:   "print",
		Short: "Print the agent menus, for the file menus install wrote",
		Long: `Prints the Lua of the agent menus. Rex runs this through the file that menus
install wrote, each time it loads its config, so the menus are those of the
rex-agents installed now. It reads no config and contacts nothing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprint(cmd.OutOrStdout(), script)
			return err
		},
	}, &cobra.Command{
		Use:   "install",
		Short: "Write the agent menus beside Rex's init.lua",
		Long: `Writes rex-agents.lua in the folder of Rex's init.lua: the folder of the file
REX_CONFIG names, else $XDG_CONFIG_HOME/rex, else ~/.config/rex. It never edits
init.lua.

The file loads the menus from rex-agents each time Rex loads its config, so an
upgrade needs only rex config reload, or the next Rex start. The file keeps the
paths of rex-agents and rex, and the REX_AGENTS_*, XDG_CONFIG_HOME and
XDG_STATE_HOME variables of this shell. Run it again when rex-agents or rex
moves, or one of those variables changes.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			path, err := d.Menus.Install(cmd.Context())
			if err != nil {
				return &ExitError{ExitFailed, err.Error()}
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\nadd this line to init.lua, once:\n  pcall(require, \"rex-agents\")\nthen run: rex config reload\nafter an upgrade of rex-agents, only rex config reload is needed\n", path)
			return err
		},
	})
	return c
}
