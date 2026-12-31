package rex

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

// holdsPipes is a stub that leaves a child holding its stdout and stderr.
const holdsPipes = "sleep 8 &\n"

// prompt is well under the stubs' sleeps and well over any wait Run may add.
const prompt = 5 * time.Second

func stub(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rex")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunSaysACallTimedOut(t *testing.T) {
	r := ExecRunner{Binary: stub(t, "exec sleep 8\n"), Timeout: 200 * time.Millisecond}
	_, err := r.Run(context.Background(), "", "ls")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("not a deadline: %v", err)
	}
	if msg := err.Error(); !strings.HasPrefix(msg, "rex ls: timed out after ") || strings.Contains(msg, "exit -1") {
		t.Fatal(msg)
	}
}

func TestRunKeepsTheCallersCancel(t *testing.T) {
	r := ExecRunner{Binary: stub(t, "exec sleep 8\n"), Timeout: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err := r.Run(ctx, "", "ls")
	if !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

// The timeout passes while Run is still waiting on the child's pipes.
func TestRunKeepsTheStatusOfACallThatExitedBeforeItsTimeout(t *testing.T) {
	r := ExecRunner{Binary: stub(t, holdsPipes+"exit 3\n"), Timeout: 500 * time.Millisecond}
	start := time.Now()
	_, err := r.Run(context.Background(), "", "ls")
	var x *ExitError
	if took := time.Since(start); took > prompt || !errors.As(err, &x) || x.Code != 3 {
		t.Fatalf("%s: %v", took, err)
	}
}

func TestRunIsNotHeldByAChildPastItsTimeout(t *testing.T) {
	r := ExecRunner{Binary: stub(t, holdsPipes+"wait\n"), Timeout: 200 * time.Millisecond}
	start := time.Now()
	_, err := r.Run(context.Background(), "", "ls")
	if took := time.Since(start); took > prompt || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%s: %v", took, err)
	}
}

func TestRunKeepsTheOutputOfACallWhoseChildStays(t *testing.T) {
	r := ExecRunner{Binary: stub(t, holdsPipes+"echo ok\n"), Timeout: time.Minute}
	start := time.Now()
	out, err := r.Run(context.Background(), "", "ls")
	if took := time.Since(start); took > prompt || err != nil || string(out) != "ok\n" {
		t.Fatalf("%s: %q %v", took, out, err)
	}
}

func TestStreamIsNotHeldByAChildPastItsContext(t *testing.T) {
	r := ExecRunner{Binary: stub(t, holdsPipes+"wait\n")}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	st, err := r.Stream(ctx, "events")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(st)
	err = st.Err()
	if took := time.Since(start); took > prompt || err == nil {
		t.Fatalf("%s: %v", took, err)
	}
}

func TestStreamThatEndedWellHasNoErrorWhenAChildStays(t *testing.T) {
	// The child holds stderr only, so stdout ends with the command.
	r := ExecRunner{Binary: stub(t, "sleep 8 >/dev/null &\necho ok\n")}
	st, err := r.Stream(context.Background(), "events")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	out, _ := io.ReadAll(st)
	err = st.Err()
	if took := time.Since(start); took > prompt || err != nil || string(out) != "ok\n" {
		t.Fatalf("%s: %q %v", took, out, err)
	}
}

func TestATimedOutCallToAnotherMachineSaysSo(t *testing.T) {
	p := Peer{Run: ExecRunner{Binary: stub(t, "exec sleep 8\n"), Timeout: 200 * time.Millisecond}, Session: "rex-agents"}
	to := remote.Dest{Name: "mac", Server: "mac", Program: []string{"rex-agents"}}
	_, err := p.Call(context.Background(), to, remote.Origin{}, []string{"list-agents"})
	var unreachable *remote.UnreachableError
	if !errors.As(err, &unreachable) {
		t.Fatal(err)
	}
	if msg := err.Error(); !strings.HasPrefix(msg, "no reply from mac: rex -S mac ls --json: timed out after ") {
		t.Fatal(msg)
	}
}
