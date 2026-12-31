package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
)

// DoctorCmd is `doctor [--json]`.
func DoctorCmd(d app.Doctor) *cobra.Command {
	c := &cobra.Command{
		Use:   "doctor [--json]",
		Short: "Check this machine's setup and name the fix for what is wrong",
		Long: "Checks the config, host.name, the Rex server and the watcher service, and that the running watcher has\n" +
			"this command's version, config file and host.name. When SSH_AUTH_SOCK is set, checks that an SSH agent\n" +
			"answers there. Then checks the connection to each other machine with one list-agents there. Prints one\n" +
			"line per check, with the command that fixes it. Exits 1 if a check of this machine failed, 3 if only a\n" +
			"connection does not work; other warnings alone exit 0. It changes nothing.",
		Args: cobra.NoArgs,
	}
	asJSON := jsonFlag(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		r, err := d.Run(cmd.Context())
		if err != nil {
			return err
		}
		if *asJSON {
			if err := printJSON(cmd.OutOrStdout(), r); err != nil {
				return err
			}
		} else {
			for _, res := range r.Results {
				line := fmt.Sprintf("%s %s: %s", res.Status, res.Name, res.Detail)
				if res.Fix != "" {
					line += " (fix: " + res.Fix + ")"
				}
				fmt.Fprintln(cmd.OutOrStdout(), oneLine(line))
			}
		}
		switch r.Outcome {
		case app.DoctorFailed:
			return &ExitError{Code: ExitFailed}
		case app.DoctorDisconnected:
			return &ExitError{Code: ExitDisconnected}
		}
		return nil
	}
	return c
}
