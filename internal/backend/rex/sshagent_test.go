package rex

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/remote"
)

func TestSSHAgentSessionIsFoundOnTheOtherMachine(t *testing.T) {
	s := &scripted{rules: []rule{
		{has: []string{"-S", peerServer, "session", "ls"}, out: `{"sessions":[{"session_id":"` + sess + `"}]}`},
		{has: []string{"-S", peerServer, "window", "ls"}, out: fixture(t, "window_ls.json")},
		{has: []string{"-S", peerServer, "ls", "--json"}, out: fixture(t, "remote_ls_two.json")},
	}}
	a := SSHAgent{Peer: Peer{Run: s, Session: "rex-agents"}, Servers: New(s, testOptions, func(string) string { return "" })}
	for pane, want := range map[string]string{"": lowSession, blk: sess} {
		got, err := a.Session(context.Background(), remote.Dest{Name: "box", Server: peerServer}, pane)
		if err != nil || got != want {
			t.Errorf("Session(%q) = %q, %v; want %q", pane, got, err, want)
		}
	}
}

func TestSSHAgentForwardRunsRexAndPassesItsStatusOn(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "rex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := SSHAgent{Binary: bin}
	for agent, want := range map[string][]string{
		"":           {"-S", peerServer, "forward", "ssh-agent", "--session", sess},
		"/tmp/agent": {"-S", peerServer, "forward", "ssh-agent", "--session", sess, "--agent", "/tmp/agent"},
	} {
		var out bytes.Buffer
		code, err := a.Forward(remote.Dest{Server: peerServer}, sess, agent, nil, &out, &out)
		if got := strings.Fields(out.String()); err != nil || code != 3 || !slices.Equal(got, want) {
			t.Errorf("agent %q: exit %d, %v, argv %q; want exit 3, argv %q", agent, code, err, got, want)
		}
	}
}

func TestSSHAgentForwardedIsAnActiveForwardInRexsAgentDirectory(t *testing.T) {
	for listing, want := range map[string]bool{
		`{"forwards":[{"state":"active","listen":"/run/user/1000/rex/agent/b956719a/f-fb15ac9aa24d"}]}`:   true,
		`{"forwards":[{"state":"orphaned","listen":"/run/user/1000/rex/agent/b956719a/f-fb15ac9aa24d"}]}`: false,
		`{"forwards":[{"state":"active","listen":"127.0.0.1:8080"}]}`:                                     false,
		`{"forwards":[]}`: false,
	} {
		s := &scripted{rules: []rule{{has: []string{"-S", peerServer, "forward", "ls", "-s", sess, "--json"}, out: listing}}}
		got, err := SSHAgent{Peer: Peer{Run: s}}.Forwarded(context.Background(), remote.Dest{Server: peerServer}, sess)
		if err != nil || got != want {
			t.Errorf("%s: %t, %v; want %t", listing, got, err, want)
		}
	}
}

func TestSSHAgentForwardHandsAHangupOrTerminationToRexAsAnInterrupt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "rex")
			// Bounded, so it ends even when no cleanup runs.
			script := "#!/bin/sh\necho $$ >\"$0.pid\"\ntrap 'exit 7' INT\ntrap 'exit 9' HUP TERM\necho up\n" +
				"i=0; while [ $i -lt 30 ]; do sleep 1; i=$((i+1)); done\nexit 1\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if b, err := os.ReadFile(bin + ".pid"); err == nil {
					if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
						// The group, and the pid for a rex that did not get one.
						_ = syscall.Kill(-pid, syscall.SIGKILL)
						_ = syscall.Kill(pid, syscall.SIGKILL)
					}
				}
			})
			pr, pw := io.Pipe()
			type result struct {
				code int
				err  error
			}
			res := make(chan result, 1)
			go func() {
				code, err := SSHAgent{Binary: bin}.Forward(remote.Dest{Server: peerServer}, sess, "", nil, pw, io.Discard)
				res <- result{code, err}
			}()
			if _, err := bufio.NewReader(pr).ReadString('\n'); err != nil {
				t.Fatal(err)
			}
			go func() { _, _ = io.Copy(io.Discard, pr) }()
			b, err := os.ReadFile(bin + ".pid")
			if err != nil {
				t.Fatal(err)
			}
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid || pgid == syscall.Getpgrp() {
				t.Fatalf("rex's process group %d (%v), its pid %d, ours %d: want a group of its own", pgid, err, pid, syscall.Getpgrp())
			}
			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				t.Fatal(err)
			}
			select {
			case r := <-res:
				if r.err != nil || r.code != 7 {
					t.Fatalf("exit %d, %v; want 7, the script's status on SIGINT", r.code, r.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("rex was not stopped")
			}
		})
	}
}
