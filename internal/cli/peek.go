package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
)

func peekPromptCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "peek-prompt -w PANE [--rex-only] [--json]",
		Short: "Show the prompt a blocked agent is waiting on",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			loc, done, err := d.pane(cmd, args)
			if done || err != nil {
				return err
			}
			ref := loc.Ref
			v, err := app.PeekPrompt(cmd.Context(), loc.Reader, d.Config.Rules(), ref)
			if err != nil {
				return goneErr(err)
			}
			return printPrompt(cmd, ref, v)
		},
	}
	paneFlag(c)
	rexOnlyFlag(c)
	jsonFlag(c)
	return c
}

func peekInputCmd(get getter) *cobra.Command {
	c := &cobra.Command{
		Use:   "peek-input -w PANE [--json]",
		Short: "Show what is typed in an agent's input box, apart from its dim suggestion",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := get()
			if err != nil {
				return err
			}
			ref, done, err := d.viaWindow(cmd, d.oneCall(cmd, args, 0))
			if done {
				return err
			}
			in, err := app.PeekInput(cmd.Context(), d.Backend, d.Adapters, ref)
			if err != nil {
				return &ExitError{ExitFailed, err.Error()}
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(cmd.OutOrStdout(), map[string]any{"pane": ref.Pane, "typed": in.Typed, "suggestion": in.Suggestion})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "typed: %q\nsuggestion: %q\n", in.Typed, in.Suggestion)
			return nil
		},
	}
	paneFlag(c)
	jsonFlag(c)
	return c
}

// printPrompt prints what peek-prompt found on the pane, as JSON or text.
func printPrompt(cmd *cobra.Command, ref backend.PaneRef, v app.PromptView) error {
	ps, waiting, lines, prompt := v.PaneState, v.Waiting, v.Lines, v.Prompt
	out := map[string]any{"pane": ref.Pane, "waiting": waiting, "state": string(ps.State)}
	if waiting {
		if ps.Rec != nil {
			out["kind"], out["msg"] = ps.Rec.Kind, ps.Rec.Msg
		}
		out["lines"] = lines
		if prompt != nil {
			out["prompt"] = *prompt
		}
	}
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return printJSON(cmd.OutOrStdout(), out)
	}
	if !waiting {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "not waiting (%s)\n", oneLine(string(ps.State)))
		return err
	}
	if ps.Rec != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %s %s\n", oneLine(string(ps.State)), oneLine(ps.Rec.Kind), oneLine(ps.Rec.Msg))
	}
	for _, l := range lines {
		fmt.Fprintln(cmd.OutOrStdout(), oneLine(l))
	}
	if prompt != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "\nprompt %s; choose with: rex-agents respond -w %s N --prompt %s\n", prompt.ID, ref.Pane, prompt.ID)
		for _, o := range prompt.Options {
			fmt.Fprintf(cmd.OutOrStdout(), "  %d. %s\n", o.N, oneLine(o.Label))
		}
	}
	return nil
}
