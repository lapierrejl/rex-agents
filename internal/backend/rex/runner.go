package rex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// notFoundExit is the exit status rex gives for a block, window or session
// that does not exist.
const notFoundExit = 3

// Runner is the rex CLI. It is an interface so the backend can be tested
// against recorded output.
type Runner interface {
	// Run returns stdout. A non-zero exit is an *ExitError.
	Run(ctx context.Context, stdin string, args ...string) ([]byte, error)
	// Stream starts a long-running command and returns its stdout.
	Stream(ctx context.Context, args ...string) (Stream, error)
}

// Stream is a running command's stdout. Err, once reading has ended, says why
// the command stopped, with its stderr.
type Stream interface {
	io.ReadCloser
	Err() error
}

type ExitError struct {
	Args   []string
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("rex %s: exit %d: %s", strings.Join(e.Args, " "), e.Code, strings.TrimSpace(e.Stderr))
}

// ExecRunner runs the real binary. It never autostarts a server: a dead
// server is the watcher's cue to wait and reconnect, not to start one.
type ExecRunner struct {
	Binary  string
	Timeout time.Duration
}

func (r ExecRunner) args(args []string) []string {
	return append([]string{"--autostart=false"}, args...)
}

func (r ExecRunner) Run(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.Binary, r.args(args)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if err := cmd.Run(); err != nil {
		var x *exec.ExitError
		if errors.As(err, &x) {
			return nil, &ExitError{Args: args, Code: x.ExitCode(), Stderr: errb.String()}
		}
		return nil, err
	}
	return out.Bytes(), nil
}

type execStream struct {
	io.ReadCloser
	cmd    *exec.Cmd
	stderr *bytes.Buffer
	args   []string
	once   sync.Once
	err    error
}

func (s *execStream) Err() error {
	s.once.Do(func() {
		werr := s.cmd.Wait()
		var x *exec.ExitError
		if errors.As(werr, &x) {
			s.err = &ExitError{Args: s.args, Code: x.ExitCode(), Stderr: s.stderr.String()}
		} else {
			s.err = werr
		}
	})
	return s.err
}

func (s *execStream) Close() error {
	_ = s.ReadCloser.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	s.Err()
	return nil
}

func (r ExecRunner) Stream(ctx context.Context, args ...string) (Stream, error) {
	cmd := exec.CommandContext(ctx, r.Binary, r.args(args)...)
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execStream{ReadCloser: out, cmd: cmd, stderr: stderr, args: args}, nil
}

func wrapNotFound(err error) error {
	var x *ExitError
	if errors.As(err, &x) && x.Code == notFoundExit {
		return fmt.Errorf("%w: %v", backend.ErrNoPane, err)
	}
	return err
}
