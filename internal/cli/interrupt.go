package cli

import (
	"errors"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/core"
)

func interruptCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "interrupt -w PANE [PROMPT] [--json]",
		Short: "Stop a working agent's turn, then queue PROMPT first for it",
		Long: `Presses the agent's interrupt_key, but only if the pane is working when read and
again just before the key: an idle, blocked or gone agent is left untouched and it
exits 1. It then waits up to timing.interrupt_timeout for the agent to rest; if it
does not, it exits 2 and queues nothing. A PROMPT the queue would refuse, a full
queue included, is refused before any key. Given PROMPT, it puts it at the head of
the pane's queue, ahead of the entries already there, which it lists by id; then,
if the input box holds text, presses the agent's clear_input_keys. With no PROMPT
the box is left as it is, and the watcher may type the queued entries and the
mail wake line once the agent rests. Exit 5: the agent was stopped but PROMPT was
not queued, or was queued (its id is printed) and the box was not cleared.`,
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			if len(args) == 1 && args[0] == "" {
				return &ExitError{ExitFailed, "PROMPT is empty: leave it out to only stop the agent"}
			}
			timeout := d.Config.Timing.InterruptTimeout.Std()
			ref, done, err := d.viaWindow(cmd, d.oneCall(cmd, args, timeout))
			if done {
				return err
			}
			from, _ := d.caller(cmd)
			in := app.Interrupter{
				Backend: d.Backend, Rules: d.Config.Rules(), Dialogs: d.Dialogs, Marks: d.Marks,
				Reader: app.DirectReader{Backend: d.Backend, Adapters: d.Adapters}, Waiter: d.waiter(), Timeout: timeout,
				Enqueue: d.enqueue(cmd),
			}
			if len(args) == 0 {
				st, err := in.Stop(cmd.Context(), ref)
				if err != nil {
					return interruptErr(err)
				}
				return printStopped(cmd, ref.Pane, st)
			}
			out, err := in.StopThenQueue(cmd.Context(), ref, from, args[0])
			var notCleared *app.NotCleared
			if errors.As(err, &notCleared) {
				if perr := printStoppedThenQueued(cmd, ref.Pane, out); perr != nil {
					return perr
				}
				return &ExitError{ExitStopped, notCleared.Error()}
			}
			if err != nil {
				return interruptErr(err)
			}
			return printStoppedThenQueued(cmd, ref.Pane, out)
		},
	}
	paneFlag(c)
	jsonFlag(c)
	return c
}

// interruptErr gives a failed interrupt its exit status: 1 when nothing was
// pressed or the prompt was refused, 2 when the agent did not rest in time, 5
// when it was stopped and its prompt then not queued.
func interruptErr(err error) error {
	var refusal *app.Refusal
	var t *app.WaitTimeout
	var notQueued *app.NotQueued
	switch {
	case errors.As(err, &refusal):
		return &ExitError{ExitFailed, "nothing was pressed: " + oneLine(refusal.Error())}
	case errors.As(err, &t):
		return &ExitError{ExitTimeout, oneLine(t.Msg)}
	case errors.As(err, &notQueued):
		return &ExitError{ExitStopped, notQueued.Error()}
	}
	return queueErr(goneErr(err))
}

func printStopped(cmd *cobra.Command, pane string, st core.State) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(cmd.OutOrStdout(), map[string]any{"pane": pane, "state": st})
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "interrupted %s; it is %s\n", pane, st)
	return err
}

func printStoppedThenQueued(cmd *cobra.Command, pane string, q app.Queued) error {
	behind := make([]entryRow, len(q.Behind))
	for i, e := range q.Behind {
		behind[i] = newEntryRow(app.QueueRow{Entry: e, Pane: pane})
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(cmd.OutOrStdout(), map[string]any{"pane": pane, "state": q.State, "id": q.Entry.ID, "box": q.Box, "behind": behind})
	}
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "interrupted %s; it is %s\n", pane, q.State)
	switch q.Box {
	case app.BoxCleared:
		fmt.Fprintln(w, "cleared the text left in its input box")
	case app.BoxKept:
		fmt.Fprintf(w, "its input box holds text and agents.%s has no clear_input_keys: the prompt waits until the box is empty\n", q.Harness)
	case app.BoxNotCleared:
		fmt.Fprintln(w, "its input box was not cleared: the prompt waits until the box is empty")
	}
	fmt.Fprintf(w, "queued %s for %s, first in its queue\n", q.Entry.ID, pane)
	if len(behind) == 0 {
		return nil
	}
	fmt.Fprintln(w, "still queued behind it (remove stale ones with queue rm ID):")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, r := range behind {
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", r.ID, r.State, clip(oneLine(r.Text), 60))
	}
	return tw.Flush()
}
