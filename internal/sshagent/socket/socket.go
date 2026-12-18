// Package socket asks an SSH agent on a unix socket for its identities.
package socket

import (
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/lapierrejl/rex-agents/internal/sshagent"
)

const defaultTimeout = 2 * time.Second

// requestIdentities is SSH_AGENTC_REQUEST_IDENTITIES: a length of 1, then
// message type 11.
var requestIdentities = []byte{0, 0, 0, 1, 11}

// Agent counts any framed reply as answering, so an agent with no keys
// answers. Timeout bounds the whole exchange; zero means 2 s.
type Agent struct {
	Timeout time.Duration
}

var _ sshagent.Answerer = Agent{}

func (a Agent) Answer(ctx context.Context, socket string) error {
	timeout := a.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if _, err := conn.Write(requestIdentities); err != nil {
		return fmt.Errorf("sending the request: %w", err)
	}
	header := make([]byte, 5)
	if _, err := io.ReadFull(conn, header); err != nil {
		return fmt.Errorf("reading the reply: %w", err)
	}
	return nil
}
