package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend"
	"github.com/lapierrejl/rex-agents/internal/backend/fake"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/remote"
	sshfake "github.com/lapierrejl/rex-agents/internal/sshagent/fake"
	"github.com/lapierrejl/rex-agents/internal/store"
	"github.com/lapierrejl/rex-agents/internal/store/memory"
)

// doctorOn is doctor over a machine whose config names /cfg/config.toml and
// host.name here, with a running watcher that recorded info.
func doctorOn(t *testing.T, be *fake.Fake, hostName string, info store.WatcherInfo) app.Doctor {
	t.Helper()
	return doctorWith(t, be, &remote.Fake{}, hostName, info)
}

// doctorWith is doctorOn with peer as the way to other machines.
func doctorWith(t *testing.T, be *fake.Fake, peer *remote.Fake, hostName string, info store.WatcherInfo) app.Doctor {
	t.Helper()
	cfg := config.Defaults()
	cfg.File, cfg.Host.Name = "/cfg/config.toml", hostName
	ws := memory.NewWatcherInfo()
	if err := ws.Put(context.Background(), info); err != nil {
		t.Fatal(err)
	}
	m := &fakeMgr{installed: true, running: true}
	return app.Doctor{
		Version: "v1.0.0",
		Config:  func() (config.Config, error) { return cfg, nil },
		Machine: func() (app.DoctorMachine, error) {
			return app.DoctorMachine{
				Backend: be, Directory: remote.Directory{Config: cfg, Hosts: peer, Routes: &remote.MemoryRoutes{}}, Service: svcEnv(m, nil), WatcherInfo: ws,
				Client:   remote.Client{Peer: peer, Timeout: time.Second},
				SSHAgent: &sshfake.Answerer{}, Getenv: func(string) string { return "" },
			}, nil
		},
	}
}

var sameWatcher = store.WatcherInfo{Version: "v1.0.0", PID: 7, ConfigFile: "/cfg/config.toml", HostName: "here"}

func runDoctor(d app.Doctor, args ...string) (stdout, stderr string, code int) {
	c := cli.DoctorCmd(d)
	c.SilenceErrors, c.SilenceUsage = true, true // as the root command does
	var out, errOut bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errOut)
	c.SetArgs(args)
	code = cli.Report(c.Execute(), &errOut)
	return out.String(), errOut.String(), code
}

func TestDoctorPrintsOneLinePerCheckAndExitsZeroWhenHealthy(t *testing.T) {
	out, errOut, code := runDoctor(doctorOn(t, fake.New(), "here", sameWatcher))
	want := `ok config: loaded from /cfg/config.toml
ok host-name: host.name is here
ok rex: the Rex server answers
ok watcher-service: running
ok watcher-config: the watcher uses /cfg/config.toml and host.name here (pid 7)
ok watcher-version: the watcher runs v1.0.0, as this command does
`
	if out != want || errOut != "" || code != 0 {
		t.Fatalf("exit %d, stderr %q, stdout:\n%s", code, errOut, out)
	}
}

func TestDoctorExitsZeroOnAWarningAlone(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"b", "c"}, IDs: map[string]backend.ServerID{
		"": {Host: "h-here", Instance: "i0"}, "b": {Host: "h-b", Instance: "i1"}, "c": {Host: "h-b", Instance: "i2"},
	}}
	out, _, code := runDoctor(doctorWith(t, fake.New(), peer, "here", sameWatcher))
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if want := "warn clone b: b shares its host id h-b with another machine"; !bytes.Contains([]byte(out), []byte(want)) {
		t.Fatalf("no warning line:\n%s", out)
	}
}

func TestDoctorExitsOneWithNothingOnStderrWhenACheckFailed(t *testing.T) {
	be := fake.New()
	be.SetPingErr(errors.New("connection refused"))
	_, errOut, code := runDoctor(doctorOn(t, be, "here", sameWatcher))
	if code != cli.ExitFailed || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestDoctorExitsThreeWithNothingOnStderrWhenOnlyAConnectionDoesNotWork(t *testing.T) {
	peer := &remote.Fake{HostLabels: []string{"other"}, Answer: func(remote.Call) (remote.Reply, error) {
		return remote.Reply{}, remote.ErrUnknownOutcome
	}}
	_, errOut, code := runDoctor(doctorWith(t, fake.New(), peer, "here", sameWatcher))
	if code != cli.ExitDisconnected || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestDoctorJSON(t *testing.T) {
	be := fake.New()
	be.SetPingErr(errors.New("connection refused"))
	out, _, code := runDoctor(doctorWith(t, be, &remote.Fake{HostLabels: []string{"other"}}, "here", sameWatcher), "--json")
	var got struct {
		Results []map[string]any `json:"results"`
		Outcome string           `json:"outcome"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if code != cli.ExitFailed || got.Outcome != "failed" || len(got.Results) != 7 {
		t.Fatalf("exit %d: %+v", code, got)
	}
	if _, ok := got.Results[0]["fix"]; ok {
		t.Errorf("an ok result carries a fix: %v", got.Results[0])
	}
	if r := got.Results[2]; r["name"] != "rex" || r["status"] != "fail" || r["fix"] == "" {
		t.Errorf("rex = %v", r)
	}
	for _, r := range got.Results {
		if _, ok := r["connection"]; ok {
			t.Errorf("a result carries connection: %v", r)
		}
	}
}
