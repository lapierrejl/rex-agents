package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"syscall"

	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/remote"
)

// SSHAgent lets a session on another machine use this machine's SSH agent,
// through `rex -S SERVER forward ssh-agent`.
type SSHAgent struct {
	Peer Peer
	// Servers is this machine's backend, which reaches the other server's
	// panes.
	Servers backend.Servers
	Binary  string
}

// Session is the id of the session on server that pane is in, pane named as
// -w names one, or of the session Peer uses there when pane is "".
func (a SSHAgent) Session(ctx context.Context, to remote.Dest, pane string) (string, error) {
	if pane == "" {
		return a.Peer.session(ctx, to)
	}
	if err := a.Peer.check(ctx, to); err != nil {
		return "", err
	}
	ref, err := a.Servers.Server(to.Server).Resolve(ctx, pane)
	return ref.Session, err
}

// Forward runs rex's command until it stops and returns its exit status. Rex
// closes the forward on SIGINT but dies on SIGHUP, which leaves the session an
// agent that does not answer, and a closed terminal sends SIGHUP. So rex runs
// in its own process group, out of the terminal's reach, and an interrupt,
// hangup or termination of this process reaches it as SIGINT.
func (a SSHAgent) Forward(to remote.Dest, session, agent string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	c := exec.Command(a.Binary, sshAgentArgv(to.Server, session, agent)...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sig)
	if err := c.Start(); err != nil {
		return 0, err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-sig:
				_ = c.Process.Signal(os.Interrupt)
			case <-done:
				return
			}
		}
	}()
	err := c.Wait()
	var x *exec.ExitError
	if errors.As(err, &x) && x.ExitCode() >= 0 {
		return x.ExitCode(), nil
	}
	return 0, err
}

// Forwarded reports whether Rex on server lists an active SSH agent forward
// for session. Rex marks no forward as an SSH agent's; one listens on a socket
// in Rex's agent directory, <runtime>/rex/agent/<id>/.
func (a SSHAgent) Forwarded(ctx context.Context, to remote.Dest, session string) (bool, error) {
	server := to.Server
	out, err := a.Peer.Run.Run(ctx, "", "-S", server, "forward", "ls", "-s", session, "--json")
	if err != nil {
		return false, err
	}
	var ls struct {
		Forwards []struct{ State, Listen string } `json:"forwards"`
	}
	if err := json.Unmarshal(out, &ls); err != nil {
		return false, fmt.Errorf("rex -S %s forward ls: unreadable output: %w", server, err)
	}
	for _, f := range ls.Forwards {
		if f.State == "active" && path.Base(path.Dir(path.Dir(f.Listen))) == "agent" {
			return true, nil
		}
	}
	return false, nil
}

func sshAgentArgv(server, session, agent string) []string {
	argv := []string{"-S", server, "forward", "ssh-agent", "--session", session}
	if agent != "" {
		argv = append(argv, "--agent", agent)
	}
	return argv
}
