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

// waitDelay is how long a rex that ended or was killed gets before its pipes
// are closed on a child that still holds them.
const waitDelay = time.Second

// Runner is the rex CLI. It is an interface so the backend can be tested
// against recorded output.
type Runner interface {
	// Run returns stdout. A non-zero exit is an *ExitError, and a call killed
	// because its context ended is a *StoppedError.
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

// StoppedError is a call killed before it ended. Cause is
// context.DeadlineExceeded or context.Canceled.
type StoppedError struct {
	Args  []string
	After time.Duration
	Cause error
}

func (e *StoppedError) Error() string {
	what := "cancelled"
	if errors.Is(e.Cause, context.DeadlineExceeded) {
		what = "timed out"
	}
	return fmt.Sprintf("rex %s: %s after %s", strings.Join(e.Args, " "), what, e.After.Round(10*time.Millisecond))
}

func (e *StoppedError) Unwrap() error { return e.Cause }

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
	cmd.WaitDelay = waitDelay
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	start := time.Now()
	err := cmd.Run()
	var x *exec.ExitError
	exited := errors.As(err, &x)
	switch {
	// ErrWaitDelay is a rex that succeeded and left a child on its pipes.
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return out.Bytes(), nil
	// A rex that exited by itself keeps its status, however late.
	case ctx.Err() != nil && !(exited && x.Exited()):
		return nil, &StoppedError{Args: args, After: time.Since(start), Cause: ctx.Err()}
	case exited:
		return nil, &ExitError{Args: args, Code: x.ExitCode(), Stderr: errb.String()}
	}
	return nil, err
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
		switch {
		case errors.As(werr, &x):
			s.err = &ExitError{Args: s.args, Code: x.ExitCode(), Stderr: s.stderr.String()}
		case !errors.Is(werr, exec.ErrWaitDelay):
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
	cmd.WaitDelay = waitDelay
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
