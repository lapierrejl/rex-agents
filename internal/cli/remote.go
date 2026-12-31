package cli

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/outbox"
	"github.com/lapierrejl/rex-agents/internal/remote"
	"github.com/lapierrejl/rex-agents/internal/store"
)

// send runs a command bound for another machine there and exits as it did:
// to is the machine, pane replaces the -w value ("" for a command without
// -w), and from is the caller.
type send func(to remote.Dest, pane string, from remote.Origin) error

func unknownHost(h string) error {
	return &ExitError{ExitFailed, fmt.Sprintf("%s is not in [hosts] or in rex hosts list; add it with rex hosts add %s ENDPOINT", h, h)}
}

// located forwards the command when -w names another machine, and otherwise
// returns the pane it names here, unresolved.
func (d Deps) located(cmd *cobra.Command, s send) (here app.Located, done bool, err error) {
	l, err := d.locator().Locate(cmd.Context(), window(cmd))
	switch {
	case err != nil:
		return app.Located{}, true, &ExitError{ExitFailed, err.Error()}
	case l.Route == app.PaneHere:
		return l, false, nil
	}
	return app.Located{}, true, d.forward(cmd, l.To, l.Query, s)
}

// viaWindow is located with the pane here resolved.
func (d Deps) viaWindow(cmd *cobra.Command, s send) (here backend.PaneRef, done bool, err error) {
	l, done, err := d.located(cmd, s)
	if done {
		return backend.PaneRef{}, true, err
	}
	if l, err = d.locator().Find(cmd.Context(), l); err != nil {
		return backend.PaneRef{}, true, &ExitError{ExitFailed, err.Error()}
	}
	return l.Ref, false, nil
}

func (d Deps) destination() app.Destination {
	return app.Destination{Config: d.Config, Directory: d.Directory}
}

// hostFlag is the machine --host names: Self for this machine, whether by
// omission or by name.
func (d Deps) hostFlag(cmd *cobra.Command) (remote.Machine, error) {
	h, _ := cmd.Flags().GetString("host")
	m, err := d.Directory.Host(cmd.Context(), h)
	switch {
	case errors.Is(err, remote.ErrReservedHost):
		return remote.Machine{}, &ExitError{ExitFailed, fmt.Sprintf("--host %s: %s; leave --host out", h, app.ReservedMessage(h))}
	case errors.Is(err, remote.ErrUnknownHost):
		return remote.Machine{}, unknownHost(h)
	case err != nil:
		return remote.Machine{}, &ExitError{ExitFailed, err.Error()}
	}
	return m, nil
}

// forwardTo runs the command on m, another machine, with s.
func (d Deps) forwardTo(cmd *cobra.Command, m remote.Machine, s send) error {
	to, err := m.Dest()
	if err != nil {
		return &ExitError{ExitFailed, err.Error()}
	}
	return d.forward(cmd, to, "", s)
}

func hostFlagVar(c *cobra.Command) {
	c.Flags().String("host", "", "run on HOST, a machine in [hosts] or in rex hosts list")
}

// forward runs the command on to with s, for the caller.
func (d Deps) forward(cmd *cobra.Command, to remote.Dest, pane string, s send) error {
	caller, err := d.caller(cmd)
	if err != nil {
		return err
	}
	return s(to, pane, caller.Origin(d.Config.Host.Name))
}

// oneCall sends the caller's command line in one call, bounded by
// remote.timeout plus extra.
func (d Deps) oneCall(cmd *cobra.Command, args []string, extra time.Duration) send {
	return func(to remote.Dest, pane string, from remote.Origin) error {
		reply, err := d.client().Call(cmd.Context(), to, from, forwardArgv(cmd, args, pane, nil), extra)
		if err != nil {
			return remoteErr(err)
		}
		return printReply(cmd, to.Name, reply)
	}
}

func (d Deps) client() remote.Client {
	return remote.Client{Peer: d.Peer, Clock: d.Clock, Timeout: d.Config.Remote.Timeout.Std(), WaitSlice: d.Config.Remote.WaitSlice.Std()}
}

// inSlices sends a wait-for in slices: the caller's command line, with each
// slice's --timeout.
func (d Deps) inSlices(cmd *cobra.Command, args []string, timeoutMS int64) send {
	return func(to remote.Dest, pane string, from remote.Origin) error {
		reply, err := d.client().Wait(cmd.Context(), to, from, timeoutMS, func(ms int64) []string {
			return forwardArgv(cmd, args, pane, map[string]string{"timeout": strconv.FormatInt(ms, 10)})
		})
		if err != nil {
			return remoteErr(err)
		}
		if cmd.Name() == "entry" && remote.EntryRefused(reply) {
			return remoteErr(remote.ErrTooOld{Host: to.Name, What: "wait-for entry"})
		}
		return printReply(cmd, to.Name, reply)
	}
}

// viaOutbox sends a send-agent-message through the outbox, which holds it
// when the other machine cannot be reached. A held message exits 0: a resend
// would have a new id, so the message would arrive twice.
func (d Deps) viaOutbox(cmd *cobra.Command, args []string) send {
	return func(to remote.Dest, pane string, from remote.Origin) error {
		subject, _ := cmd.Flags().GetString("subject")
		out, err := d.mailer().Forward(cmd.Context(), to, pane, from, app.Letter{Subject: subject, Body: args[0]})
		var notHeld *outbox.NotHeldError
		switch {
		case errors.As(err, &notHeld):
			return &ExitError{ExitUnknown, oneLine(fmt.Sprintf("no reply from %s; %v", to.Name, err))}
		case errors.Is(err, store.ErrOutboxFull):
			return &ExitError{ExitFailed, fmt.Sprintf("cannot hold mail for %s: %v", to.Name, err)}
		case err != nil:
			return remoteErr(err)
		case out.Held:
			d.ensureWatcher(cmd)
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "held for %s: %s; retrying until %s%s\n", to.Name, oneLine(out.Reason), out.Until.Format(time.RFC3339), byIDNote(out.For))
			return err
		}
		return printReply(cmd, to.Name, out.Reply)
	}
}

// byIDNote is what the hold message adds for mail held by host id, which
// only a watcher of this version sends.
func byIDNote(f store.HeldFor) string {
	if _, ok := f.ID(); !ok {
		return ""
	}
	return "; the background service sends it, after an upgrade only once rex-agents service restart has run"
}

// printReply prints what the command printed on host and exits as it did.
func printReply(cmd *cobra.Command, host string, reply remote.Reply) error {
	stdout := reply.Stdout
	if asJSON, _ := cmd.Flags().GetBool("json"); !asJSON {
		stdout = eachLine(stdout, bodyLine)
	}
	fmt.Fprint(cmd.OutOrStdout(), stdout)
	fmt.Fprint(cmd.ErrOrStderr(), eachLine(reply.Stderr, bodyLine))
	if reply.Truncated {
		fmt.Fprintf(cmd.ErrOrStderr(), "rex-agents: the reply from %s was cut at its limits.remote_reply_bytes\n", host)
	}
	if reply.Exit != 0 {
		return &ExitError{Code: reply.Exit}
	}
	return nil
}

// remoteErr gives a call to another machine that failed its text and exit
// status; any other error is returned as it is.
func remoteErr(err error) error {
	var call *remote.CallError
	var tooOld remote.ErrTooOld
	var bad *remote.BadReplyError
	var changed *remote.ChangedError
	var needsName *remote.NeedsNameError
	switch {
	case errors.As(err, &changed):
		return &ExitError{ExitFailed, changed.Error()}
	case errors.As(err, &needsName):
		return &ExitError{ExitFailed, fmt.Sprintf("%s runs an older rex-agents; set host.name here to the label %s has for this machine", needsName.Host, needsName.Host)}
	case errors.Is(err, remote.ErrNoIdentity):
		return &ExitError{ExitFailed, "this machine has no Rex host id (Rex has no state directory) and no host.name; set host.name"}
	case errors.As(err, &call):
		return callErr(call)
	case errors.As(err, &tooOld):
		return &ExitError{ExitFailed, tooOld.Error()}
	case errors.As(err, &bad):
		return &ExitError{ExitFailed, fmt.Sprintf("%s answered %s with %q", bad.Host, bad.What, clip(oneLine(bad.Stdout), 200))}
	}
	return err
}

// callErr is the outcome table of DESIGN-remote.md section 4.
func callErr(e *remote.CallError) error {
	switch e.Kind {
	case remote.Unknown:
		if e.Waiting {
			return &ExitError{ExitUnknown, fmt.Sprintf("no reply from %s while waiting; it may be off the network", e.Host)}
		}
		return &ExitError{ExitUnknown, fmt.Sprintf("no reply from %s; the command may have run", e.Host)}
	case remote.NoProgram:
		return &ExitError{ExitFailed, fmt.Sprintf("rex-agents not found on %s (hosts.%s.program)", e.Host, e.Host)}
	case remote.NoReply:
		var noReply *remote.NoReplyError
		if errors.As(e.Err, &noReply) {
			return &ExitError{ExitFailed, oneLine(noReply.Error())}
		}
	}
	return &ExitError{ExitFailed, oneLine(fmt.Sprintf("no reply from %s: %v", e.Host, e.Err))}
}

// forwardArgv is the caller's own command line as cobra parsed it, with -w
// set to pane, --host dropped and the flags in set given their values, in
// place when the caller gave them and after the others when not. Every
// flag is written --name=value, so a value that starts with - stays a value,
// and -- stays where it was.
func forwardArgv(cmd *cobra.Command, args []string, pane string, set map[string]string) []string {
	var path []string
	for c := cmd; c.HasParent(); c = c.Parent() {
		path = append([]string{c.Name()}, path...)
	}
	argv := path
	cmd.Flags().Visit(func(fl *pflag.Flag) {
		switch fl.Name {
		case "host", "forward-ssh-agent":
			return
		case "window":
			argv = append(argv, "--window="+pane)
			return
		}
		v, ok := set[fl.Name]
		if !ok {
			v = fl.Value.String()
		}
		argv = append(argv, "--"+fl.Name+"="+v)
	})
	for _, name := range slices.Sorted(maps.Keys(set)) {
		if !cmd.Flags().Changed(name) {
			argv = append(argv, "--"+name+"="+set[name])
		}
	}
	if dash := cmd.ArgsLenAtDash(); dash >= 0 {
		argv = append(argv, args[:dash]...)
		argv = append(argv, "--")
		return append(argv, args[dash:]...)
	}
	return append(argv, args...)
}
