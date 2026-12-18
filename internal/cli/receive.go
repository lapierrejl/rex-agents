package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// outsidePane hides the pane receive runs in: $REX_BLOCK there names the
// throwaway block the other machine made, not the sender.
type outsidePane struct{ backend.Backend }

func (outsidePane) Self(context.Context) (backend.PaneRef, bool, error) {
	return backend.PaneRef{}, false, nil
}

func receiveCmd(get getter) *cobra.Command {
	return &cobra.Command{
		Use:   "receive [--from-host H] [--from-id ID] [--from-pane P --from-label L] [--message-id ID] -- COMMAND...",
		Short: "Run a command for another machine (used by rex-agents itself)",
		Long: "Runs COMMAND here as a caller outside a pane, on behalf of a pane on machine H, and prints " +
			"one reply line: its exit status, output and errors. Exits 0 whenever it printed one.",
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			r := receive(cmd.Context(), get, args)
			_, err := fmt.Fprintln(cmd.OutOrStdout(), r)
			return err
		},
	}
}

// receive returns the reply line for args; every failure is a reply.
func receive(ctx context.Context, get getter, args []string) string {
	limit := config.Defaults().Limits.RemoteReplyBytes
	from, argv, err := parseReceive(args)
	if err != nil {
		return refusal(err, limit)
	}
	d, err := get()
	if err != nil {
		return refusal(err, limit)
	}
	limit = d.Config.Limits.RemoteReplyBytes
	rcv, err := admit(ctx, d, from, argv[0])
	if err != nil {
		return refusal(err, limit)
	}
	return runReceived(ctx, d, rcv, argv)
}

// refusal is the reply line for a command receive did not run.
func refusal(err error, limit int) string {
	msg := fmt.Sprintf("rex-agents: receive: %v\n", err)
	return remote.EncodeReply(remote.Reply{Exit: ExitFailed, Stderr: msg}, limit)
}

// parseReceive is the sender as receive's own flags describe it, and the
// command line after --.
func parseReceive(args []string) (remote.Origin, []string, error) {
	var from remote.Origin
	fs := pflag.NewFlagSet("receive", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&from.Host, "from-host", "", "")
	fs.StringVar(&from.ID, "from-id", "", "")
	fs.StringVar(&from.Pane, "from-pane", "", "")
	fs.StringVar(&from.Label, "from-label", "", "")
	fs.StringVar(&from.MessageID, "message-id", "", "")
	if err := fs.Parse(args); err != nil {
		return remote.Origin{}, nil, err
	}
	if fs.ArgsLenAtDash() != 0 || fs.NArg() == 0 {
		return remote.Origin{}, nil, errors.New("want: receive [--from-host H] [--from-id ID] [flags] -- COMMAND...")
	}
	return from, fs.Args(), nil
}

// admit is the command as this machine knows its sender, when it runs
// command for it; the error is the refusal in the words the sender reads.
func admit(ctx context.Context, d Deps, from remote.Origin, command string) (app.Received, error) {
	rcvr := app.Receiver{Directory: d.Directory}
	rcv, err := rcvr.Admit(ctx, from)
	if err != nil {
		return app.Received{}, senderRefusal(from, err)
	}
	if !rcvr.Receivable(command) {
		return app.Received{}, fmt.Errorf("%q cannot be run from another machine", command)
	}
	return rcv, nil
}

// senderRefusal words why the sender from is refused, naming it by the name
// it claims, else by its host id. Each refusal of a name that is not this
// machine's keeps the words "so a reply could not reach it", which older
// callers read.
func senderRefusal(from remote.Origin, err error) error {
	const unreachable = "so a reply could not reach it"
	name := strconv.Quote(from.Host)
	if from.Host == "" && from.ID != "" {
		name = "the machine with host id " + from.ID
	}
	var other *remote.OtherSenderError
	switch {
	case errors.Is(err, remote.ErrOwnHost):
		return fmt.Errorf("%s is this machine's own host.name", name)
	case errors.Is(err, remote.ErrSenderHere):
		return fmt.Errorf("%s is this machine in rex hosts list, %s", name, unreachable)
	case errors.As(err, &other):
		return fmt.Errorf("%s is another machine here, %s", name, unreachable)
	case errors.Is(err, remote.ErrUnknownHost):
		return fmt.Errorf("%s is not a host in [hosts] or in rex hosts list, %s%s", name, unreachable, idReason(err))
	}
	return err
}

// idReason is why a sender's id did not stand in for its name, when it gave
// one.
func idReason(err error) string {
	for _, why := range []error{remote.ErrIDOurs, remote.ErrIDShared, remote.ErrIDUnread} {
		if errors.Is(err, why) {
			return ": " + why.Error()
		}
	}
	return ""
}

// runReceived runs argv as a caller outside a pane, for rcv's sender, and is
// its reply line.
func runReceived(ctx context.Context, d Deps, rcv app.Received, argv []string) string {
	d.Backend = outsidePane{d.Backend}
	d.received = &rcv
	root := NewRoot(func() (Deps, error) { return d, nil }, "")
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(argv)
	code := Report(root.ExecuteContext(ctx), &stderr)
	return remote.EncodeReply(remote.Reply{Exit: code, Stdout: stdout.String(), Stderr: stderr.String()}, d.Config.Limits.RemoteReplyBytes)
}
