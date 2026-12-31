// Package cli is the cobra commands. Each verb is a thin layer over app, the
// backend, the adapters and the stores, wired through Deps so tests use fakes.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/deliver"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/sshagent"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/version"
	"github.com/lapierrejl/rex-agents/internal/watcher"
)

// Deps is everything a verb needs.
type Deps struct {
	Config   config.Config
	Backend  backend.Backend
	Adapters *agent.Registry
	Clock    clock.Clock
	Queue    store.QueueStore
	Mail     store.MailStore
	Marks    store.MarkStore
	// Peer runs a command whose target is on another machine.
	Peer remote.Peer
	// Directory turns a name or an id into a machine; its Hosts is what this
	// machine's rex knows of the others.
	Directory remote.Directory
	// Servers reaches another machine's multiplexer, for the commands that
	// need nothing else there.
	Servers backend.Servers
	// Outbox sends mail to another machine, holding it when that machine
	// cannot be reached.
	Outbox *outbox.Outbox
	// Deliverer carries out `queue rm` and the drop on close-window.
	Deliverer *deliver.Deliverer
	// Dialogs answers the dialogs the config accepts.
	Dialogs *app.Dialogs
	Watcher *watcher.Watcher
	// Environ is the caller's environment; start-agent hands its REX_AGENTS_*
	// variables to the pane, so an agent talks to the same config and state as
	// whoever started it.
	Environ func() []string
	// EnsureWatcher starts the watcher service for a command that left it
	// work.
	EnsureWatcher func(ctx context.Context, warn io.Writer)
	// OnClosed drops what is kept for a closed pane (deliver.PaneClosed).
	OnClosed func(context.Context, backend.PaneRef) error
	// Menus is menus install.
	Menus app.Menus
	// ForwardSSHAgent is forward-ssh-agent; LendingStart is a start-agent
	// --host that lends the SSH agent.
	ForwardSSHAgent app.SSHAgentForward
	LendingStart    app.LendingStart
	// Service is the watcher service, and WatcherInfo what the running
	// watcher recorded about itself; doctor reads both.
	Service     app.WatcherService
	WatcherInfo store.WatcherInfoStore
	// SSHAgent asks whether an SSH agent answers on SSH_AUTH_SOCK, for doctor.
	SSHAgent sshagent.Answerer

	// received is set when the command came from another machine.
	received *app.Received
}

// Factory builds Deps on first use, so --help works without a Rex server.
type Factory func() (Deps, error)

// ExitError is a failure with an exit status. An empty Msg means the verb
// already printed its result.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

// Defined once with the statuses a reply from another machine carries.
const (
	ExitFailed  = remote.ExitFailed
	ExitTimeout = remote.ExitTimeout
	// ExitUnknown is a command sent to another machine whose reply was lost:
	// it may have run.
	ExitUnknown = remote.ExitUnknown
)

// ExitDisconnected is doctor finding this machine fine and a connection to
// another machine not working.
const ExitDisconnected = 3

// ExitStopped is interrupt having stopped the agent without finishing the
// redirect: its prompt was not queued, or the input box was not cleared.
const ExitStopped = 5

// Report prints a command's error to stderr as the program does and returns
// its exit status.
func Report(err error, stderr io.Writer) int {
	if err == nil {
		return 0
	}
	var x *ExitError
	if errors.As(err, &x) {
		if x.Msg != "" {
			fmt.Fprintln(stderr, "rex-agents:", eachLine(x.Msg, bodyLine))
		}
		return x.Code
	}
	fmt.Fprintln(stderr, "rex-agents:", eachLine(err.Error(), bodyLine))
	return ExitFailed
}

func NewRoot(f Factory, menuScript string) *cobra.Command {
	root := &cobra.Command{
		Use:   "rex-agents",
		Short: "Start, watch, prompt and mail agents in Rex panes",
		Long: `Start, watch, prompt and mail agents in Rex panes.

-w names a pane by its full id, id suffix or label. PANE@HOST names a pane on
another machine: HOST is a [hosts] entry or a label in rex hosts list. --host
HOST runs a command that takes it on that machine.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version.String(),
	}
	// Declared here so cobra adds no -v shorthand.
	root.Flags().Bool("version", false, "print the version and exit")
	root.SetVersionTemplate("{{.Version}}\n")
	var once sync.Once
	var deps Deps
	var depsErr error
	get := func() (Deps, error) {
		once.Do(func() { deps, depsErr = f() })
		return deps, depsErr
	}
	root.AddCommand(
		startAgentCmd(get), listAgentsCmd(get), waitForCmd(get),
		peekPromptCmd(get), respondCmd(get), interruptCmd(get), peekInputCmd(get), capturePaneCmd(get), closeWindowCmd(get),
		focusPaneCmd(get), menusCmd(get, menuScript),
		sendMessageCmd(get), readMessagesCmd(get), queueCmd(get), hookCmd(get), watchCmd(get),
		configCmd(), ServiceCmd(app.OSWatcherService()), receiveCmd(get), outboxCmd(get), forwardSSHAgentCmd(get),
		DoctorCmd(app.Doctor{
			Version: version.String(),
			Config:  func() (config.Config, error) { return config.Load(config.OSEnv()) },
			Machine: func() (app.DoctorMachine, error) {
				d, err := get()
				if err != nil {
					return app.DoctorMachine{}, err
				}
				return app.DoctorMachine{
					Backend: d.Backend, Directory: d.Directory, Service: d.Service, WatcherInfo: d.WatcherInfo, Client: d.client(),
					SSHAgent: d.SSHAgent, Getenv: os.Getenv,
				}, nil
			},
		}),
	)
	return root
}

type getter func() (Deps, error)

// ensureWatcher is called once a command has stored work for the watcher.
func (d Deps) ensureWatcher(cmd *cobra.Command) {
	d.EnsureWatcher(cmd.Context(), cmd.ErrOrStderr())
}

func jsonFlag(c *cobra.Command) *bool {
	return c.Flags().Bool("json", false, "print JSON")
}

func paneFlag(c *cobra.Command) {
	c.Flags().StringP("window", "w", "", "pane: full id, id suffix or label, or PANE@HOST for a pane on another machine")
	_ = c.MarkFlagRequired("window")
}

func printJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func goneErr(err error) error {
	if errors.Is(err, backend.ErrNoPane) {
		return &ExitError{ExitFailed, err.Error()}
	}
	return err
}
