package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/core"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// enqueue adds to the queue here, warning on stderr when no watcher will
// deliver it.
func (d Deps) enqueue(cmd *cobra.Command) app.Enqueue {
	return app.Enqueue{Queuer: d.queuer(), Wake: func(ctx context.Context) { d.EnsureWatcher(ctx, cmd.ErrOrStderr()) }}
}

func (d Deps) queuer() app.Queuer {
	return app.Queuer{Rules: d.Config.Rules(), Backend: d.Backend, Queue: d.Queue, Clock: d.Clock, Names: d.Directory.Names}
}

func queueCmd(get getter) *cobra.Command {
	var wait bool
	var until string
	var timeoutMS int64
	c := &cobra.Command{
		Use:   "queue -w PANE TEXT [--wait] [--until s1,s2] [--timeout ms] [--json]",
		Short: "Queue a prompt for an agent; the watcher types it when the agent is at rest",
		Long: "Adds TEXT to the pane's queue and returns at once. The watcher types and submits the head entry " +
			"when the pane rests. With --wait it then waits as wait-for entry does for the turn TEXT starts. " +
			"See also: queue ls, queue rm, wait-for entry.\n\n" +
			"A TEXT that is a subcommand's name (ls, rm) is read as that subcommand; put -- before it to queue it:\n" +
			"  rex-agents queue -w PANE -- ls",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			if !wait && (cmd.Flags().Changed("until") || cmd.Flags().Changed("timeout")) {
				return &ExitError{ExitFailed, "--until and --timeout need --wait"}
			}
			var w entryWait
			if wait {
				// Checked before anything is queued, here or on another machine.
				if w, err = entryWaitFlags(cmd, d, until, timeoutMS); err != nil {
					return err
				}
			}
			asJSON, _ := cmd.Flags().GetBool("json")
			s := d.oneCall(cmd, args, 0)
			if wait {
				s = d.queueAndWait(cmd, args[0], timeoutMS)
			}
			ref, done, err := d.viaWindow(cmd, s)
			if done {
				return err
			}
			// A caller that cannot be read queues with no By.
			from, _ := d.caller(cmd)
			if !wait {
				e, err := d.enqueue(cmd).Add(cmd.Context(), ref, from, args[0])
				if err != nil {
					return queueErr(err)
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), map[string]any{"id": e.ID, "pane": ref.Pane})
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "queued %s for %s\n", e.ID, ref.Pane)
				return err
			}
			qw := app.QueueWait{Enqueue: d.enqueue(cmd), Waiter: d.waiter()}
			e, res, err := qw.Run(cmd.Context(), ref, from, args[0], w.want, w.timeout, func(e core.Entry) {
				if !asJSON {
					fmt.Fprintf(cmd.OutOrStdout(), "queued %s for %s\n", e.ID, ref.Pane)
				}
			})
			if err != nil {
				return waitErr(err)
			}
			out := map[string]any{"id": e.ID, "pane": ref.Pane}
			maps.Copy(out, entryFields(res))
			return printEntryWait(cmd, out)
		},
	}
	paneFlag(c)
	c.Flags().BoolVar(&wait, "wait", false, "then wait for the turn TEXT starts to end, as wait-for entry does")
	untilFlag(c, &until)
	timeoutFlag(c, &timeoutMS)
	jsonFlag(c)
	c.AddCommand(queueLsCmd(get), queueRmCmd(get))
	return c
}

// queueErr gives a refused queue entry its exit status; anything else is
// returned as it is.
func queueErr(err error) error {
	if errors.Is(err, core.ErrQueueFull) || errors.Is(err, core.ErrEntryTooLarge) || errors.Is(err, core.ErrEmptyEntry) {
		return &ExitError{ExitFailed, err.Error()}
	}
	return err
}

// queueAndWait sends queue --wait for a pane on another machine: it queues
// there with queue --json, then waits there with wait-for entry.
func (d Deps) queueAndWait(cmd *cobra.Command, text string, timeoutMS int64) send {
	return func(to remote.Dest, pane string, from remote.Origin) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		waitArgv := func(ms int64, id string) []string {
			argv := []string{"wait-for", "entry", "--timeout=" + strconv.FormatInt(ms, 10)}
			if cmd.Flags().Changed("until") {
				until, _ := cmd.Flags().GetString("until")
				argv = append(argv, "--until="+until)
			}
			if asJSON {
				argv = append(argv, "--json=true")
			}
			return append(argv, id)
		}
		queued, reply, err := d.client().QueueAndWait(cmd.Context(), to, from, pane, text, timeoutMS, waitArgv, func(q remote.Queued) {
			if !asJSON {
				fmt.Fprintf(cmd.OutOrStdout(), "queued %s for %s\n", oneLine(q.ID), oneLine(q.Pane))
			}
		})
		if err != nil {
			return remoteErr(err)
		}
		if !asJSON {
			return printReply(cmd, to.Name, reply)
		}
		if out, ok := app.QueuedWaitJSON(reply, queued.ID); ok {
			return printJSON(cmd.OutOrStdout(), out)
		}
		return printReply(cmd, to.Name, reply)
	}
}

type entryRow struct {
	ID       string     `json:"id"`
	Pane     string     `json:"pane"`
	Label    string     `json:"label,omitempty"`
	State    string     `json:"state"`
	By       string     `json:"by,omitempty"`
	ByHostID string     `json:"by_host_id,omitempty"`
	QueuedAt time.Time  `json:"queued_at"`
	TypedAt  *time.Time `json:"typed_at,omitempty"`
	Text     string     `json:"text"`
}

func newEntryRow(q app.QueueRow) entryRow {
	e := q.Entry
	r := entryRow{ID: e.ID, Pane: q.Pane, Label: q.Label, State: string(e.State), By: e.By, ByHostID: e.ByHostID, QueuedAt: e.QueuedAt, Text: e.Text}
	if !e.TypedAt.IsZero() {
		t := e.TypedAt
		r.TypedAt = &t
	}
	return r
}

func queueLsCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "ls [-w PANE | --host HOST] [--json]",
		Short: "List queued entries and their state (waiting, delivering, stalled)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			host, err := d.hostFlag(cmd)
			if err != nil {
				return err
			}
			if !host.Self {
				if cmd.Flags().Changed("window") {
					return &ExitError{ExitFailed, fmt.Sprintf("give -w PANE@%s or --host %s, not both", host.Called(), host.Called())}
				}
				return d.forwardTo(cmd, host, d.oneCall(cmd, args, 0))
			}
			l, done, err := d.located(cmd, d.oneCall(cmd, args, 0))
			if done {
				return err
			}
			queued, err := d.queuer().RowsAt(cmd.Context(), d.locator(), l)
			var pane *app.PaneError
			if errors.As(err, &pane) {
				return &ExitError{ExitFailed, err.Error()}
			}
			switch {
			case errors.Is(err, store.ErrUnreadablePane):
				fmt.Fprintln(cmd.ErrOrStderr(), "rex-agents:", err)
			case err != nil:
				return err
			}
			rows := make([]entryRow, len(queued))
			for i, q := range queued {
				rows[i] = newEntryRow(q)
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(cmd.OutOrStdout(), map[string]any{"entries": rows})
			}
			now := d.Clock.Now()
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tPANE\tSTATE\tAGE\tBY\tTEXT")
			for _, r := range rows {
				label := r.Label
				if label == "" {
					label = backend.ShortID(r.Pane)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, oneLine(label), r.State, ago(now.Sub(r.QueuedAt)), oneLine(r.By), clip(oneLine(r.Text), 60))
			}
			return tw.Flush()
		},
	}
	c.Flags().StringP("window", "w", "", "only this pane's entries; PANE@HOST lists them on HOST")
	hostFlagVar(c)
	jsonFlag(c)
	return c
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return s
}

func queueRmCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "rm ID [--host HOST]",
		Short: "Remove a queued entry; removing a stalled one releases the queue behind it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			host, err := d.hostFlag(cmd)
			if err != nil {
				return err
			}
			if !host.Self {
				return d.forwardTo(cmd, host, d.oneCall(cmd, args, 0))
			}
			if err := d.Deliverer.RemoveEntry(cmd.Context(), args[0]); err != nil {
				if errors.Is(err, store.ErrNoEntry) {
					return &ExitError{ExitFailed, err.Error()}
				}
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "removed %s\n", args[0])
			return err
		},
	}
	hostFlagVar(c)
	return c
}
