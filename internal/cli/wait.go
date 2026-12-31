package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/core"
)

func waitForCmd(get getter) *cobra.Command {
	wf := &cobra.Command{Use: "wait-for", Short: "Wait for something to happen"}
	var until string
	var timeoutMS int64
	c := &cobra.Command{
		Use:   "agent-state -w PANE --until s1,s2 [--timeout ms] [--json]",
		Short: "Wait until an agent is in one of the given states",
		Long: `Returns at once if the pane is already in one of the states. Exits 1 if the pane
is gone and 2 on timeout. needs_input and errored are accepted for the states
listed in states.aliases (blocked and error by default).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			ref, done, err := d.viaWindow(cmd, d.inSlices(cmd, args, timeoutMS))
			if done {
				return err
			}
			want, err := app.ParseStates(until, d.Config.States)
			if err != nil {
				return &ExitError{ExitFailed, err.Error()}
			}
			timeout, err := app.TimeoutOf(timeoutMS)
			if err != nil {
				return &ExitError{ExitFailed, err.Error()}
			}
			ps, err := d.waiter().WaitState(cmd.Context(), ref, want, timeout)
			if err != nil {
				return waitErr(err)
			}
			out := map[string]any{"pane": ref.Pane, "state": string(ps.State)}
			if ps.Rec != nil {
				out["kind"], out["msg"] = ps.Rec.Kind, ps.Rec.Msg
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(cmd.OutOrStdout(), out)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), ps.State)
			return err
		},
	}
	paneFlag(c)
	untilFlag(c, &until)
	timeoutFlag(c, &timeoutMS)
	_ = c.MarkFlagRequired("until")
	jsonFlag(c)
	wf.AddCommand(c, waitForEntryCmd(get))
	return wf
}

func (d Deps) waiter() app.Waiter {
	return app.Waiter{Backend: d.Backend, Adapters: d.Adapters, Queue: d.Queue, Clock: d.Clock,
		Poll: d.Config.Timing.Poll.Std(), Rules: d.Config.Rules()}
}

// waitErr gives a failed wait its exit status: 2 for a timeout, 1 for the
// rest. A cancelled context passes through.
func waitErr(err error) error {
	var t *app.WaitTimeout
	switch {
	case errors.As(err, &t):
		return &ExitError{ExitTimeout, oneLine(t.Msg)}
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return &ExitError{ExitFailed, err.Error()}
}

// entryWait is what a wait for a queue entry's turn to end waits for.
type entryWait struct {
	want    map[core.State]bool
	timeout time.Duration
}

// waitEntry waits as w says for entry id and returns what to print, as JSON
// fields.
func (d Deps) waitEntry(ctx context.Context, id string, w entryWait) (map[string]any, error) {
	r, err := d.waiter().WaitEntry(ctx, id, w.want, w.timeout)
	if err != nil {
		return nil, waitErr(err)
	}
	return entryFields(r), nil
}

// entryFields is a finished entry wait as JSON fields.
func entryFields(r app.EntryResult) map[string]any {
	out := map[string]any{"pane": r.Pane, "entry": r.Entry, "state": string(r.State)}
	if r.Rec != nil {
		out["kind"], out["msg"] = r.Rec.Kind, r.Rec.Msg
	}
	return out
}

// entryWaitFlags reads --until and --timeout for a wait on a queue entry.
// --until defaults to states.turn_end plus needs_input and errored.
func entryWaitFlags(cmd *cobra.Command, d Deps, until string, timeoutMS int64) (entryWait, error) {
	if !cmd.Flags().Changed("until") {
		until = app.TurnEndUntil(d.Config.States)
	}
	want, err := app.ParseStates(until, d.Config.States)
	if err != nil {
		return entryWait{}, &ExitError{ExitFailed, err.Error()}
	}
	timeout, err := app.TimeoutOf(timeoutMS)
	if err != nil {
		return entryWait{}, &ExitError{ExitFailed, err.Error()}
	}
	return entryWait{want: want, timeout: timeout}, nil
}

// printEntryWait prints a finished entry wait: the state, or with --json the fields.
func printEntryWait(cmd *cobra.Command, out map[string]any) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(cmd.OutOrStdout(), out)
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), out["state"])
	return err
}

func waitForEntryCmd(get getter) *cobra.Command {
	var until string
	var timeoutMS int64
	c := &cobra.Command{
		Use:   "entry ID [--host HOST] [--until s1,s2] [--timeout ms] [--json]",
		Short: "Wait until the turn a queued prompt started has ended",
		Long: `Waits until the pane has taken queue entry ID and then reached one of the
states, or is in one of the never-type states while ID is still queued. A
state from before ID was typed does not count. --until defaults to
states.turn_end plus needs_input and errored. Exits 1 if ID stalls, is removed
or is unknown, or the pane is gone, and 2 on timeout.`,
		Args: cobra.ExactArgs(1),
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
				return d.forwardTo(cmd, host, d.inSlices(cmd, args, timeoutMS))
			}
			w, err := entryWaitFlags(cmd, d, until, timeoutMS)
			if err != nil {
				return err
			}
			res, err := d.waitEntry(cmd.Context(), args[0], w)
			if err != nil {
				return err
			}
			return printEntryWait(cmd, res)
		},
	}
	hostFlagVar(c)
	untilFlag(c, &until)
	timeoutFlag(c, &timeoutMS)
	jsonFlag(c)
	return c
}

func untilFlag(c *cobra.Command, until *string) {
	c.Flags().StringVar(until, "until", "", "comma-separated states")
}

func timeoutFlag(c *cobra.Command, ms *int64) {
	c.Flags().Int64Var(ms, "timeout", 0, "give up after this many milliseconds (0 waits for ever)")
}
