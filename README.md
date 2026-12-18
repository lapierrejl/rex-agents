# rex-agents

An unofficial tool for Rex. Not made or endorsed by Superlogical.
MIT licensed; see [`LICENSE`](LICENSE).

Start, watch, prompt and mail coding agents (Claude Code, omp, Codex)
running in Rex terminal panes, on macOS and Linux. A queued prompt or a wake
for new mail is typed into a pane only while its agent is at rest, never into
one that is working or waiting on a permission prompt. Panes can be on the
machine's own Rex server or, across machines, on another machine's. The
commands follow tuios's agent commands, so scripts written for tuios need few
changes.

**[`docs/GUIDE.md`](docs/GUIDE.md) is the user guide**: install, everyday
use, several machines, held mail, every config key, management and
troubleshooting. `docs/DESIGN.md` and `docs/DESIGN-remote.md` are the design
contract, with the measurements behind it. `docs/config.example.toml` is an
annotated config file with every key.

## Quick start

```sh
go install github.com/lapierrejl/rex-agents/cmd/rex-agents@latest   # or pin a tag
rex-agents service install
rex-agents start-agent claude --name worker --cwd "$PWD"   # from a shell in a Rex pane
```

The guide's section 2 covers hooks and a check that it works.

## Tests

```sh
go test ./...
```

No Rex server or network is needed. The rules run against a fake clock, a fake
backend and in-memory stores. `go vet ./...` and `GOOS=linux go build ./...`
should also pass. CI runs the vet, build and tests on Linux and macOS for every
pull request.

## Live tests

These start real agents and spend their tokens, so each script refuses to run
unless `REX_AGENTS_LIVE=1` is set; `go test ./...` never starts an agent or
connects to Rex. They need a local Rex server and the agents installed and logged in. Each
harness's folder-trust dialog is accepted by rex-agents itself, because the
throwaway config sets `dialogs.trust = "accept"`; a run exits BLOCKED only on a
login screen or a trust dialog that config did not accept. The Codex run
needs one rule file installed once, which loop.sh names when it is missing
(`tests/live/harness/codex.rules`, copied to `~/.codex/rules/`): Codex's own sandbox
refuses the `rex-agents` command's connection to Rex, and the rule lets that
command run outside it. Set
`REX_AGENTS_E2E_ROOT` to keep a run's files out of the default root.

```sh
REX_AGENTS_LIVE=1 tests/live/run-all.sh                    # claude, omp, codex; fake orchestrator
REX_AGENTS_LIVE=1 REX_AGENTS_E2E_ORCHESTRATOR=claude tests/live/loop.sh claude   # real Claude orchestrator
REX_AGENTS_LIVE=1 tests/live/turn-end.sh claude            # a worker that ends its turn over a background command is woken (or omp)
REX_AGENTS_LIVE=1 tests/live/service.sh                    # service install, start, stop, restart, uninstall
REX_AGENTS_LIVE=1 tests/live/remote.sh HOST                # orchestrator here, Claude worker on HOST's Rex server (rex -S HOST);
                                                           # REX_AGENTS_E2E_HOST_GO, REX_AGENTS_E2E_HOST_CLAUDE: absolute paths on HOST when
                                                           # its login PATH lacks go or claude; REX_AGENTS_E2E_GO: this machine's go
REX_AGENTS_LIVE=1 tests/live/remote-reply.sh HOST          # does a ~6 MiB reply line come back whole from HOST over rex -S
REX_AGENTS_LIVE=1 tests/live/remote-outbox.sh HOST         # mail held while a person makes HOST unreachable (e.g. off the
                                                           # network), delivered once when it is back; measures M1-M3
                                                           # (docs/DESIGN-remote.md). Stopping a Rex server kept running
                                                           # by a service does not last.
```

Runs build their own `rex-agents` into the e2e root and use a throwaway state
dir and config. `service.sh` uses a unique label and removes it on exit.
