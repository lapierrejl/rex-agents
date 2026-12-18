package socket_test

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/sshagent/socket"
)

// sockPath is a socket path in a short temp directory: macOS caps a unix
// socket path near 104 bytes, and t.TempDir can exceed it.
func sockPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "agent.sock")
}

// listen serves each connection with serve on a new socket.
func listen(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	path := sockPath(t)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); serve(c) }()
		}
	}()
	return path
}

func TestAnAgentWithNoKeysAnswers(t *testing.T) {
	got := make(chan []byte, 1)
	path := listen(t, func(c net.Conn) {
		req := make([]byte, 5)
		_, _ = io.ReadFull(c, req)
		got <- req
		// SSH_AGENT_IDENTITIES_ANSWER with a count of 0.
		_, _ = c.Write([]byte{0, 0, 0, 5, 12, 0, 0, 0, 0})
	})
	if err := (socket.Agent{}).Answer(context.Background(), path); err != nil {
		t.Fatalf("an agent with no keys: %v", err)
	}
	if req := <-got; !slices.Equal(req, []byte{0, 0, 0, 1, 11}) {
		t.Errorf("request = % x", req)
	}
}

func TestNoAgentAnswers(t *testing.T) {
	dangling := sockPath(t)
	if err := os.Symlink(sockPath(t), dangling); err != nil {
		t.Fatal(err)
	}
	silent := listen(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	for name, path := range map[string]string{
		"a dangling symlink":            dangling,
		"a listener that never replies": silent,
	} {
		t.Run(name, func(t *testing.T) {
			if err := (socket.Agent{Timeout: 50 * time.Millisecond}).Answer(context.Background(), path); err == nil {
				t.Fatal("answered")
			}
		})
	}
}
