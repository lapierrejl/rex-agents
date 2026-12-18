package rex

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/backend"
)

// TestLiveSmoke drives the real rex binary in a throwaway session of its own.
// It skips when rex is absent or no server answers, and never touches another
// session.
func TestLiveSmoke(t *testing.T) {
	bin, err := exec.LookPath("rex")
	if err != nil {
		t.Skip("rex is not installed")
	}
	r := ExecRunner{Binary: bin, Timeout: 10 * time.Second}
	b := New(r, testOptions, func(string) string { return "" })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := b.Ping(ctx); err != nil {
		t.Skipf("no rex server: %v", err)
	}

	label := "rexagents-smoke-" + time.Now().Format("150405")
	out, err := r.Run(ctx, "", "new", label, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var made struct {
		Session string `json:"session_id"`
	}
	if err := json.Unmarshal(out, &made); err != nil || made.Session == "" {
		t.Fatalf("no session id in %s: %v", out, err)
	}
	session := made.Session
	defer r.Run(context.Background(), "", "session", "kill", session)

	ref, err := b.CreatePane(ctx, backend.PaneSpec{
		Session: session, TabLabel: "agents", Label: "smoke-1",
		Argv: []string{"bash", "-c", `printf '\033]7501;state=working:app=smoke\007'; printf '\033[2mdim\033[0m typed\n'; sleep 30`},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.CreatePane(ctx, backend.PaneSpec{
		Session: session, TabLabel: "agents", Label: "smoke-2", Argv: []string{"sleep", "30"},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := b.Resolve(ctx, "smoke-2")
	if err != nil || got != second {
		t.Fatalf("Resolve: %v %v", got, err)
	}
	panes, _ := b.ListPanes(ctx)
	for _, p := range panes {
		if p.Ref == ref && p.TabLabel != "agents" {
			t.Errorf("tab label %q", p.TabLabel)
		}
	}

	var rec *backend.StatusRecord
	var screen backend.Screen
	for i := 0; i < 40; i++ {
		rec, _ = b.Status(ctx, ref)
		screen, _ = b.Capture(ctx, ref)
		if rec != nil && strings.Contains(screen.Text(), "typed") {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if rec == nil || rec.State != "working" || rec.App != "smoke" {
		t.Fatalf("status %+v", rec)
	}
	if plain, dim := screen.Lines[0].Split(); plain != " typed" || dim != "dim" {
		t.Fatalf("screen %q %q", plain, dim)
	}
	if pid, _, err := b.Foreground(ctx, ref); err != nil || pid != rec.OwnerPID {
		t.Fatalf("foreground %d owner %d %v", pid, rec.OwnerPID, err)
	}

	if err := b.ClosePane(ctx, second); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Status(ctx, second); !strings.Contains(errString(err), "no such pane") {
		t.Fatalf("closed pane: %v", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
