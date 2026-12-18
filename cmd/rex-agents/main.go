// rex-agents builds the object graph from config and runs the command.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/lapierrejl/rex-agents/internal/agent"
	"github.com/lapierrejl/rex-agents/internal/app"
	"github.com/lapierrejl/rex-agents/internal/backend/rex"
	"github.com/lapierrejl/rex-agents/internal/cli"
	"github.com/lapierrejl/rex-agents/internal/clock"
	"github.com/lapierrejl/rex-agents/internal/config"
	"github.com/lapierrejl/rex-agents/internal/lock"
	"github.com/lapierrejl/rex-agents/internal/paths"
	"github.com/lapierrejl/rex-agents/internal/service"
	"github.com/lapierrejl/rex-agents/internal/sshagent/socket"
	"github.com/lapierrejl/rex-agents/internal/sshagent/tab"
	"github.com/lapierrejl/rex-agents/internal/wire"
)

func deps() (cli.Deps, error) {
	cfg, err := config.Load(config.OSEnv())
	if err != nil {
		return cli.Deps{}, err
	}
	reg, err := agent.NewRegistry(cfg)
	if err != nil {
		return cli.Deps{}, err
	}
	state, err := paths.StateDir(os.Getenv, cfg.Paths.StateDir)
	if err != nil {
		return cli.Deps{}, err
	}
	clk := clock.Real{}
	logf := func(format string, args ...any) { fmt.Fprintf(os.Stderr, "rex-agents: "+format+"\n", args...) }
	st, err := wire.OpenStore(cfg, state, clk, logf)
	if err != nil {
		return cli.Deps{}, err
	}
	runner := rex.ExecRunner{Binary: cfg.Rex.Binary, Timeout: cfg.Rex.CallTimeout.Std()}
	opt := rex.Options{
		Split: cfg.Layout.Split, Urgent: cfg.States.NeverType,
		EventBuffer: cfg.Rex.EventBuffer, EventLineBytes: cfg.Rex.EventLineBytes,
		Locker: lock.Files{Dir: filepath.Join(state, "locks"), Poll: cfg.Timing.Poll.Std()},
		Tabs:   st.Tabs(), OnError: func(err error) { logf("%v", err) },
	}
	be := rex.New(runner, opt, os.Getenv)
	rexPeer := rex.Peer{Run: runner, Session: cfg.Remote.Session}
	dir, peer := wire.Machines(cfg, st, rexPeer, rexPeer, logf)
	g := wire.Build(cfg, state, st, be, peer, dir, reg, clk, logf)
	agentFwd := rex.SSHAgent{Peer: rexPeer, Servers: be, Binary: cfg.Rex.Binary}
	exe, err := os.Executable()
	if err != nil {
		exe = "rex-agents"
	}
	svc := app.OSWatcherService()
	svc.Config = func() (config.Config, error) { return cfg, nil }
	return cli.Deps{
		Config: cfg, Backend: be, Servers: be, Peer: peer, Directory: dir, Outbox: g.Outbox, Adapters: reg, Clock: clk,
		Queue: g.Store.Queue(), Mail: g.Store.Mail(), Marks: g.Store.Marks(),
		Deliverer: g.Deliverer, Dialogs: g.Dialogs, Watcher: g.Watcher, Environ: os.Environ, EnsureWatcher: cli.EnsureWatcher(svc), OnClosed: g.Deliverer.PaneClosed,
		ForwardSSHAgent: app.SSHAgentForward{Directory: dir, Agent: agentFwd},
		LendingStart: app.LendingStart{Peer: peer, Lender: app.Lender{Program: exe, Keeper: tab.Tab{
			Backend: be, Agent: agentFwd, Program: exe, Env: cfg.ChildEnv(os.Environ()),
		}}},
		SSHAgent: socket.Agent{},
		Menus: app.Menus{
			Config: cfg, LookPath: exec.LookPath, Executable: os.Executable, Environ: os.Environ,
			File: rex.MenuFile{Getenv: os.Getenv, Home: os.UserHomeDir, Write: service.WriteFile},
		},
		Service: svc, WatcherInfo: g.Store.WatcherInfo(),
	}, nil
}

func main() {
	if err := cli.NewRoot(deps, rex.MenuScript()).Execute(); err != nil {
		os.Exit(cli.Report(err, os.Stderr))
	}
}
