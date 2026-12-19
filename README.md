# rex-agents

rex-agents starts coding agents (Claude Code, omp, Codex) in Rex terminal
panes on macOS and Linux, and lets you or another agent give them work: queue a
prompt for an agent, or leave it mail. Text is typed into an agent's pane only
while the agent is at rest, never while it is working, waiting on a permission
prompt, or holding a draft in its input box.

An unofficial tool for Rex. Not made or endorsed by Superlogical.
MIT licensed; see [`LICENSE`](LICENSE).

## What you need

- Rex, with its server running. `rex ls` lists your sessions.
- Go 1.24 or later, to build rex-agents.
- At least one harness, installed and logged in: `claude`, `omp` or `codex`.
  Run it once by hand to log in.

On Linux, also run `systemctl --user enable rex.service`, so that the Rex server
comes back after a reboot.

## Install and a first run

```sh
go install github.com/lapierrejl/rex-agents/cmd/rex-agents@latest   # or pin a release: @vX.Y.Z
rex-agents service install
```

Check: `command -v rex-agents` prints a path (if not, add Go's bin directory to
`PATH`), and `service install` prints `program:`, `rex:` and `unit:` lines. It
does not start the watcher, the process that types into panes; the commands
below start it when they leave it work.

From a shell in a Rex pane, start an agent in a throwaway folder. The variable
lets `start-agent` answer the harness's folder-trust dialog, and the harness
records the folder as trusted; leave it out to answer the dialog yourself. For
Codex, change `claude` to `codex` and `CLAUDE` to `CODEX`. For omp, change
`claude` to `omp` and leave the variable out.

```sh
mkdir -p /tmp/ra-check && cd /tmp/ra-check
REX_AGENTS_AGENTS_CLAUDE_DIALOGS_TRUST=accept rex-agents start-agent claude --name worker --cwd /tmp/ra-check
rex-agents list-agents
```

Expect `ready: claude in pane block:… (worker)` and an `argv: claude` line, then
a row with `worker`, `claude` and `idle`.

Queue it a prompt:

```sh
rex-agents queue -w worker --wait --timeout 120000 "Reply with the single word OK."
rex-agents capture-pane -w worker --lines 20
```

Expect `queued q1 for block:…`, then `done` once the agent has answered. The
capture shows the prompt and the reply.

Send it mail:

```sh
rex-agents send-agent-message -w worker --subject hello 'A test message. No reply is needed.'
```

Expect `sent #1 to block:…`. Once the agent has been at rest a short while, the
watcher types `You have 1 unread message from <your pane's label>. Read it with:
rex-agents read-agent-messages --unread` into its pane, and the agent runs that
command. If it asks permission first, see
[Permission prompts](docs/GUIDE.md#permission-prompts). When you are done,
`rex-agents close-window -w worker` closes the pane.

## Menus in Rex

Rex's command palette can list your agents, answer their prompts, queue to them
and interrupt them: see [Menus in Rex](docs/GUIDE.md#menus-in-rex).

## Where to go next

The [user guide](docs/GUIDE.md) covers:

- [Hooks](docs/GUIDE.md#hooks-optional): recommended, so that Claude Code and
  Codex hear about mail during a turn, and no agent is held up by its own
  background commands
- [Everyday use](docs/GUIDE.md#3-everyday-use): every command and state
- [Several machines](docs/GUIDE.md#4-several-machines), and
  [adding and removing one](docs/GUIDE.md#5-adding-and-removing-a-machine)
- [Held mail](docs/GUIDE.md#6-held-mail)
- [Configuration reference](docs/GUIDE.md#7-configuration-reference), with an
  annotated [example file](docs/config.example.toml)
- [Managing it](docs/GUIDE.md#8-managing-it)
- [Troubleshooting](docs/GUIDE.md#9-troubleshooting)

For work on rex-agents itself: [development and tests](docs/DEVELOPMENT.md), and
the design contract, [`DESIGN.md`](docs/DESIGN.md) and
[`DESIGN-remote.md`](docs/DESIGN-remote.md).
