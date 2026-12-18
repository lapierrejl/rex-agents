package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/service"
)

// ServiceCmd is `service install|start|stop|restart|uninstall|status`.
func ServiceCmd(svc app.WatcherService) *cobra.Command {
	sc := &cobra.Command{Use: "service", Short: "Run the watcher as a per-user service"}
	var program string
	install := &cobra.Command{
		Use:   "install [--program PATH]",
		Short: "Install the watcher service, without starting it",
		Long: "Writes a launchd job (macOS) or a systemd user unit (Linux) for `watch`. It does not start it, and it is not\n" +
			"started at login or boot: start-agent, queue and send-agent-message start it when work needs it, or run\n" +
			"`service start`. Once running it is restarted after a crash, and stays up until `service stop`.\n" +
			"The unit runs rex-agents as found on PATH, and carries rex.binary as an absolute path in\n" +
			"REX_AGENTS_REX_BINARY; the config file is never edited. Running it again changes nothing; a running watcher\n" +
			"whose unit changed is restarted onto the new one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := svc.Install(cmd.Context(), program)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "program: %s (%s)\nrex: %s\nunit: %s\n", res.Program, programSource(res.Source), res.Rex, res.Unit)
			return nil
		},
	}
	install.Flags().StringVar(&program, "program", "", "the rex-agents the service runs (default: found on PATH)")

	restart := &cobra.Command{
		Use:   "restart",
		Short: "Restart the watcher service, e.g. after an upgrade",
		Long: "Restarts the watcher so it runs the current binary, if it is running; a stopped watcher stays stopped. " +
			"An upgrade that keeps the program path leaves the unit unchanged, so install does not restart it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			restarted, unit, err := svc.Restart(cmd.Context())
			if err != nil {
				return notInstalledErr(err)
			}
			if !restarted {
				fmt.Fprintln(cmd.OutOrStdout(), "not running; left stopped:", unit)
				return nil
			}
			fmt.Fprintln(cmd.OutOrStdout(), "restarted:", unit)
			return nil
		},
	}

	start := &cobra.Command{
		Use: "start", Short: "Start the watcher service if it is installed and not running", Args: cobra.NoArgs,
		Long: "The same start the work-creating commands do. The service manager then restarts the watcher after a crash.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := svc.Start(cmd.Context())
			if err != nil {
				return err
			}
			switch res {
			case app.WatcherAbsent:
				return &ExitError{ExitFailed, service.ErrNotInstalled.Error()}
			case app.WatcherRunning:
				fmt.Fprintln(cmd.OutOrStdout(), "already running")
			default:
				fmt.Fprintln(cmd.OutOrStdout(), "started")
			}
			return nil
		},
	}

	stop := &cobra.Command{
		Use: "stop", Short: "Stop the watcher service until the next start", Args: cobra.NoArgs,
		Long: "The unit stays installed. The next start-agent, queue or send-agent-message starts the watcher again.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			unit, err := svc.Stop(cmd.Context())
			if err != nil {
				return notInstalledErr(err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "stopped:", unit)
			return nil
		},
	}

	uninstall := &cobra.Command{
		Use: "uninstall", Short: "Stop and remove the watcher service", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			unit, err := svc.Uninstall(cmd.Context())
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "removed:", unit)
			return nil
		},
	}

	var asJSON *bool
	status := &cobra.Command{
		Use: "status [--json]", Short: "Say whether the watcher service is installed and running", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := svc.Status(cmd.Context())
			if err != nil {
				return err
			}
			if *asJSON {
				if err := printJSON(cmd.OutOrStdout(), map[string]any{"installed": st.Installed, "status": st.Text, "unit": st.Unit}); err != nil {
					return err
				}
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), st.Text)
			}
			if !st.Installed {
				return &ExitError{Code: ExitFailed}
			}
			return nil
		},
	}
	asJSON = jsonFlag(status)
	sc.AddCommand(install, start, stop, restart, uninstall, status)
	return sc
}

func programSource(s app.ProgramSource) string {
	switch s {
	case app.ProgramFromFlag:
		return "--program"
	case app.ProgramOnPath:
		return "found on PATH"
	}
	return "this executable; " + app.ProgramName + " is not on PATH"
}

// notInstalledErr gives "not installed" an exit status of 1 and the manager's
// message; anything else is returned as it is.
func notInstalledErr(err error) error {
	if errors.Is(err, service.ErrNotInstalled) {
		return &ExitError{ExitFailed, err.Error()}
	}
	return err
}

// EnsureWatcher is Deps.EnsureWatcher: it starts the watcher for a command
// that just left it work, and warns, never fails: the work is stored either
// way and waits for the watcher.
func EnsureWatcher(svc app.WatcherService) func(context.Context, io.Writer) {
	return func(ctx context.Context, warn io.Writer) {
		res, err := svc.EnsureStarted(ctx)
		switch {
		case err != nil:
			fmt.Fprintf(warn, "rex-agents: the watcher service did not start: %v\n", err)
		case res == app.WatcherAbsent:
			fmt.Fprintf(warn, "rex-agents: the watcher service is not installed, so nothing delivers this until it runs; run `rex-agents service install`\n")
		}
	}
}
