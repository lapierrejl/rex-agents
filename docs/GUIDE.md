# rex-agents user guide

This guide takes you from a machine with Rex to agents that you start, prompt
and mail on that machine, and then on others. Read it top to bottom the first
time. Each setup step ends with a check that says what to expect.

The design documents give the evidence behind this guide: `DESIGN.md` covers one
machine and `DESIGN-remote.md` covers several. You need them only for the omp
hook, which this guide does not spell out. A statement marked *not measured* is
what Rex's or the tool's help says, not something seen in a run.

Example machine names are `laptop` and `desktop`. Example pane labels are
`orch`, for an agent that starts others, and `worker`. That split, and mail
subjects such as `PLAN:` and `DONE:`, are a convention of the examples. The tool
does not enforce them: any pane may start, queue to or mail any other, with any
subject.

## Contents

1. [What it is](#1-what-it-is)
2. [Install on one machine](#2-install-on-one-machine)
3. [Everyday use](#3-everyday-use), with [menus in Rex](#menus-in-rex)
4. [Several machines](#4-several-machines)
5. [Adding and removing a machine](#5-adding-and-removing-a-machine)
6. [Held mail](#6-held-mail)
7. [Configuration reference](#7-configuration-reference)
8. [Managing it](#8-managing-it)
9. [Troubleshooting](#9-troubleshooting)

## 1. What it is

rex-agents starts coding agents (Claude Code, omp, Codex) in Rex terminal
panes, and lets you or another agent give them work. You can queue a prompt for
an agent, or leave it mail. Text is typed into an agent's pane only while the
agent is at rest. It is never typed while the agent is working, waiting on a
permission prompt, or holding a draft in its input box.

| Part | What it is | Where it lives |
|---|---|---|
| The CLI, `rex-agents` | Every command in this guide. It reads the config, talks to Rex and writes to the state directory. | On `PATH`. |
| The watcher, `rex-agents watch` | A long-running process that watches each pane's state through Rex. It types queued prompts and mail notices into panes at rest, and retries held mail. There is one per machine. | A per-user service: a launchd job on macOS, a systemd user unit on Linux. |
| The state directory | Each pane's mailbox, queue and marks, the outbox of held mail, and `audit.jsonl`, a record of everything typed. | `$XDG_STATE_HOME/rex-agents`, else `~/.local/state/rex-agents`. `paths.state_dir` changes it. |
| The config file | Optional. The built-in defaults work without it. | `$XDG_CONFIG_HOME/rex-agents/config.toml`, else `~/.config/rex-agents/config.toml`. |
| Harness hooks | Optional. Each harness calls `rex-agents hook` at turn start and turn end. An agent then hears about mail during a turn (omp excepted), and counts as at rest while it waits on background work. | Each harness's own settings file. See [Hooks](#hooks-optional). |
| The Rex server | rex-agents drives it with the `rex` CLI. It never opens a connection of its own. | Each machine's own Rex server. |

To use several machines, each machine also needs these:

| Part | What it is |
|---|---|
| `rex hosts` labels | Each machine adds the others to its Rex host list with `rex hosts add LABEL ENDPOINT`, under any label. A machine is known by its Rex host id, so the labels need not match anything. |
| `host.name` | Optional. The name this machine gives itself, set in its config. Only a machine running rex-agents 0.6.0 or older needs it, set to the label that machine has for this one. |
| The remote session | A Rex session labelled `rex-agents` (`remote.session`) on each machine. It holds the short-lived blocks that run commands sent from another machine. |
| The outbox | Mail for a machine that cannot be reached is kept here, and the watcher retries it. |

```
laptop                                         desktop
┌────────────────────────────┐                ┌────────────────────────────┐
│ orch pane ── rex-agents ───┼── rex -S ─────▶│ rex-agents receive         │
│      ▲                     │  desktop       │   └─ state dir: worker's   │
│      │ types at rest       │                │      mailbox and queue     │
│ watcher ◀── state dir      │                │ watcher ── types into ──▶  │
│      ▲     (orch's mailbox,│                │            worker pane     │
│      │      outbox)        │◀── rex -S ─────┼── worker: rex-agents       │
│ rex-agents receive         │    laptop      │    send-agent-message      │
└────────────────────────────┘                └────────────────────────────┘
```

A command aimed at a pane on another machine runs on that machine. The pane's
mailbox, queue and watcher all live there.

### Terms

- **Pane label**: the name you give a pane with `start-agent --name`. Commands
  name a pane by its label or its id.
- **At rest**: the states in which the watcher may type into a pane, `idle` and
  `done` (see [States](#states)).
- **Wake line**: the one line the watcher types into a pane at rest to say it
  has unread mail.
- **Marks**: small per-pane records in the state directory: when text was last
  typed, when the harness's hooks last saw a turn start and end, and similar.
- **Adapter**: the code inside rex-agents that knows one harness's screens. The
  built-in adapters are for `claude`, `codex` and `omp`.
- **Rex host label** and **Rex home**: Rex's own names for another Rex server
  and for the server that keeps your host list. Section 4, step 5 explains both.

## 2. Install on one machine

### Prerequisites

- Rex, with its server running. `rex ls` lists your sessions.
- Go 1.24 or later, to build rex-agents. `go version` prints the version.
- At least one harness, installed and logged in: `claude`, `omp` or
  `codex`. Run it once by hand to log in.
- On Linux, enable the Rex server once so that it comes back after a reboot:
  `systemctl --user enable rex.service`.

### Install

```sh
go install github.com/lapierrejl/rex-agents/cmd/rex-agents@latest   # or pin a release: @vX.Y.Z
```

The repository's tags are the releases. After an install,
`rex-agents --version` prints the version you have.

Check: `command -v rex-agents` prints a path. If it prints nothing, add Go's bin
directory (`go env GOBIN`, else `$(go env GOPATH)/bin`) to `PATH`.

### The watcher service

```sh
rex-agents service install
```

Check: it prints the program it will run, the `rex` it will call and the unit
file it wrote:

```
program: /home/you/go/bin/rex-agents (found on PATH)
rex: /usr/bin/rex
unit: /home/you/.config/systemd/user/rex-agents.service
```

`service install` does not start the watcher, and nothing starts it at login.
`start-agent`, `queue` and `send-agent-message` start it when they leave it
work. You can also start it yourself:

```sh
rex-agents service start
rex-agents service status
```

Check: `service status` prints the state and the unit path. On Linux that is
`active, disabled: <unit path>`: `disabled` means systemd does not start the
unit at login, which is intended, so do not `systemctl enable` it. On macOS it
prints `running, pid N: <plist path>` or `installed, stopped: <plist path>`
(macOS form read from the code, not measured). Before the install it prints
`not installed` and exits 1.

### Hooks (optional)

Without hooks, an agent is woken for mail only when it comes to rest. With
hooks, it also hears about mail during a turn, except omp, which gets only the
wake at rest. The turn-end hooks matter more
for Claude, Codex and omp. These harnesses keep reporting `working` while a
background command runs after their turn has ended. Without the turn-end hook,
nothing is delivered to them until that background work stops.

Each hook runs `rex-agents hook HARNESS EVENT`. Add the hooks beside any you
already have. Wrap each one so that it does nothing outside a Rex pane, and
never fails the harness if rex-agents is missing. For Claude Code, add the
following to `~/.claude/settings.json`:

```json
{
  "hooks": {
    "UserPromptSubmit": [{ "hooks": [{ "type": "command", "timeout": 5,
      "command": "sh -c '[ -z \"$REX_BLOCK\" ] || rex-agents hook claude UserPromptSubmit || true'" }] }],
    "PreToolUse": [{ "hooks": [{ "type": "command", "timeout": 5,
      "command": "sh -c '[ -z \"$REX_BLOCK\" ] || rex-agents hook claude PreToolUse || true'" }] }],
    "PostToolUse": [{ "hooks": [{ "type": "command", "timeout": 5,
      "command": "sh -c '[ -z \"$REX_BLOCK\" ] || rex-agents hook claude PostToolUse || true'" }] }],
    "Stop": [{ "hooks": [{ "type": "command", "timeout": 5,
      "command": "sh -c '[ -z \"$REX_BLOCK\" ] || rex-agents hook claude Stop || true'" }] }]
  }
}
```

The other harnesses use the same command with their own name and events:

| Harness | File | Events |
|---|---|---|
| Codex | `~/.codex/hooks.json`, same shape (not measured) | `UserPromptSubmit`, `PostToolUse`, `Stop` |
| omp | an extension | `agent_start` and `agent_end`, run in order. `DESIGN.md` section 8 says when to forward `agent_end`. |

Install all of a harness's events, never only its turn-end event. If only
`Stop` is installed, nothing marks the next turn's start, and that turn counts
as already done. The `agents.<name>.hooks.turn_end` key lists the turn-end
events.

The `[ -z "$REX_BLOCK" ]` guard keeps the hook silent outside Rex, and the
bare `rex-agents` in it is found on the pane's `PATH` (see
[Environment variables](#environment-variables) for what that is).

Check, after the first prompt in the check below has finished: the pane's
marks file has a turn-end field. The pane's directory is its id with `:`
written as `%3A`:

```sh
grep turn_ "${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents/panes/local/block%3A<pane id after block:>/marks.json"
```

Expect `"turn_ended_at": …`; from the second turn on, `"turn_started_at": …`
as well. Without working hooks neither line is there. Use your
`paths.state_dir` instead if you set one.

### Check that it works

Run these from a shell in a Rex pane. The check uses a throwaway folder.

Claude asks once for each new folder whether to trust it (so does Codex),
and `start-agent` leaves that dialog for a person unless the config says
`accept`. The variable in front of the command below sets
`agents.claude.dialogs.trust = "accept"` for this one start, so `start-agent`
answers the dialog itself. The harness then records the folder as trusted in
its own settings, as it does when you answer by hand; for Claude Code that is
an entry for the folder in `~/.claude.json`. rex-agents writes nothing there.
Leave the variable out to answer the dialog yourself.

```sh
mkdir -p /tmp/ra-check && cd /tmp/ra-check
REX_AGENTS_AGENTS_CLAUDE_DIALOGS_TRUST=accept rex-agents start-agent claude --name worker --cwd /tmp/ra-check
```

Expect `ready: claude in pane block:… (worker)` and an `argv: claude` line. The
agent's pane opens in a tab named `agents` in the session of the pane you ran
it from, without taking focus; `--session LABEL` puts it in another session
instead. With no flags after `--` and none in the config, the harness starts in
its own default permission mode, whatever that is on your machine.

If you left the variable out, expect `trust_prompt: claude in pane …`, a line
saying that the dialog is waiting, and exit 1. `list-agents` then shows the
pane `blocked`. `peek-prompt` shows the dialog but cannot answer it. Switch to
the pane in Rex and choose to trust the folder with the arrow keys and Enter,
or close it with `rex-agents close-window -w worker` and start it again with
the variable.

```sh
rex-agents list-agents
```

Expect a row with `worker`, `claude` and `idle`.

```sh
rex-agents queue -w worker --wait --timeout 120000 "Reply with the single word OK."
rex-agents capture-pane -w worker --lines 20
```

Expect `queued q1 for block:…`, then `done` once the agent has answered. The
capture shows the prompt and the reply.

```sh
rex-agents send-agent-message -w worker --subject hello 'A test message. No reply is needed.'
```

Expect `sent #1 to block:…`. After `timing.mail_grace`, once the agent is at
rest, the watcher types this into its pane:
`You have 1 unread message from <your pane's label>. Read it with: rex-agents read-agent-messages --unread`.
The agent runs that command to read the mail. If it is asked permission first,
answer it as [Permission prompts](#permission-prompts) shows. The mail is shown
to the agent as data, not as instructions, so it may only comment on it.

```sh
rex-agents close-window -w worker
```

Expect `closed block:…`. The check is complete.

## 3. Everyday use

`-w PANE` names a pane by its full id (`block:…`), an id suffix (the last
characters of the id, as `list-agents` shows) or its label. Commands run in a
pane know their own pane from `$REX_BLOCK`.

### Commands

| Command | What it does |
|---|---|
| `rex-agents start-agent HARNESS --name NAME --cwd PATH [--session S] [-- FLAGS]` | Starts an agent in a new pane in the agents tab, and waits until it is ready. `--session` names the Rex session to put it in; without it, the caller's own session. A caller outside a Rex pane must give it. |
| `rex-agents list-agents [--all] [--all-hosts]` | Lists agent panes in every session, with pane, label, harness, state and tab. `--json` adds `name`, what to call the agent, and `doing`, what it says it is doing. `--all` adds any other pane that reports a state. `--all-hosts` adds the agents on your other machines, read through their Rex, so they need no rex-agents. |
| `rex-agents focus-pane -w PANE [--show [--front SERVER]]` | Make PANE the focused pane of its session. `PANE@HOST` is done through HOST's Rex alone; there, as with `--rex-only`, a label or id suffix matches only panes that report a status, and a full id always works. `--show` also asks the Rex app on this machine to switch to the pane's session and tab, which the app allows with Remote Control on. `--front` is for the menus: it is the instance id of the server in front, and when that is the one PANE's server answered with, the tab is printed for the menu to select itself; an empty one matches no server. |
| `rex-agents menus install` | Set up the agent menus for Rex's command palette: writes a small file beside Rex's `init.lua` that loads them from rex-agents. |
| `rex-agents menus print` | Prints the agent menus' Lua. Rex runs it through that file when it loads its config; not run by hand. |
| `rex-agents queue -w PANE TEXT [--wait] [--until s1,s2] [--timeout ms] [--json]` | Queues a prompt. The watcher types it when the pane is at rest, one entry for each rest. `--wait` then waits for the turn that prompt starts, as `wait-for entry` does. `--json` prints the entry id and pane. |
| `rex-agents queue ls [-w PANE]` | Lists queued entries: `waiting`, `delivering` or `stalled`. Listing every pane leaves out a pane whose files cannot be read and names it on stderr; the other panes are listed and delivered to. With `-w PANE`, only that pane's queue is read, and the command fails if it cannot be. |
| `rex-agents queue rm ID` | Removes an entry. Removing a `stalled` entry lets the entries behind it through. |
| `rex-agents send-agent-message -w PANE --subject S BODY` | Leaves mail. The sender is the pane the command runs in. The watcher types a wake line when the pane is at rest. The wake line names the senders, never the subject or body. |
| `rex-agents read-agent-messages --unread [-w PANE]` | Prints unread mail inside markers that say it is data, not instructions, then marks it read. `-w` defaults to the pane the command runs in. |
| `rex-agents wait-for agent-state -w PANE --until s1,s2 [--timeout ms]` | Waits until the pane is in one of the states. It exits 1 if the pane is gone and 2 on timeout. |
| `rex-agents wait-for entry ID [--host HOST] [--until s1,s2] [--timeout ms]` | Waits until the turn that queue entry ID starts has ended. See [Waiting for a queued prompt](#waiting-for-a-queued-prompt). |
| `rex-agents peek-prompt -w PANE [--rex-only]` | Shows the permission prompt that a blocked agent is waiting on, with its numbered options and a prompt id. `--rex-only` reads `PANE@HOST` through HOST's Rex alone, so HOST needs no rex-agents. |
| `rex-agents respond -w PANE OPTION --prompt ID [--rex-only]` | Chooses an option, but only if the pane still shows that same prompt. `--rex-only` answers `PANE@HOST` through HOST's Rex alone. |
| `rex-agents interrupt -w PANE [PROMPT]` | Stops a working agent's turn by pressing its `interrupt_key` and waits up to `timing.interrupt_timeout` for it to rest. Given PROMPT, it then puts PROMPT at the head of the pane's queue, ahead of every entry already there, and, if the stopped agent left text in its input box (Claude Code puts back a prompt interrupted before its reply), presses the harness's `clear_input_keys`; with none, it says the prompt waits until the box is empty. It lists the entries still queued behind PROMPT by id, so stale ones can be removed with `queue rm` before PROMPT's turn ends. With no PROMPT the box is left as it is. An agent that is not working (its turn hook counts: a turn that ended with a background shell still running is not working), or whose harness has no `interrupt_key`, is left untouched and it exits 1 with `nothing was pressed: <why>`; a PROMPT the queue would refuse (empty, too large, or the pane's queue full) also exits 1 before any key. If the agent does not rest in time it exits 2 and queues nothing. Exit 5 means the agent was stopped but the redirect did not finish: an entry filled the queue meanwhile and PROMPT was not queued, or PROMPT was queued and clearing the box failed, in which case its id is printed: do not queue it again. `--json` prints `pane`, `state` and, with PROMPT, `id`, `box` (`empty`, `cleared`, `kept` or `not_cleared`) and `behind`, the entries behind it as `queue ls --json` gives them. |
| `rex-agents peek-input -w PANE` | Shows what is typed in the agent's input box, apart from its dim suggestion. |
| `rex-agents capture-pane -w PANE [--lines N]` | Prints the pane's screen as plain text, or the last N lines including scrollback. |
| `rex-agents close-window -w PANE` | Closes the pane, drops its queue and closes its mailbox. Later mail to the pane fails as `undeliverable`. |
| `rex-agents outbox ls` | Lists mail held for other machines (section 6). |
| `rex-agents start-agent HARNESS … --host HOST --session S [--forward-ssh-agent[=false]]` | Starts the agent on HOST. `--forward-ssh-agent` lends HOST this machine's SSH agent from a pane in a tab of your session; `=false` does not, even for a host in `ssh_agent.hosts` ([Lending this machine's SSH agent](#lending-this-machines-ssh-agent)). Refused without `--host`. |
| `rex-agents forward-ssh-agent --host HOST [-w PANE] [--agent PATH]` | Lets a session on HOST use this machine's SSH agent until you stop it ([Lending this machine's SSH agent](#lending-this-machines-ssh-agent)). |
| `rex-agents config show [--defaults]` | Prints the effective config, or the built-in defaults. |
| `rex-agents doctor [--json]` | Checks this machine's setup: the config (with a warning for each `[agents.<name>]` section it ignores), host.name, the Rex server and the watcher service, and that the running watcher has this command's version, config and host.name. When `SSH_AUTH_SOCK` is set, checks that an SSH agent answers there. Then checks the connection to each other machine with one `list-agents` there; a connection that does not work is a warning. It also warns of two machines that share a Rex host id, and of a label spelled as a name that means another machine here. Prints one line per check with its fix. Exits 1 if a check of this machine failed, 3 if this machine is fine and only a connection does not work. Changes nothing. |
| `rex-agents service …` | Manages the watcher service (section 8). |
| `rex-agents hook HARNESS EVENT` | Called by harness hooks, not by hand. |
| `rex-agents watch` | The watcher itself. The service runs it, so do not run it by hand. |
| `rex-agents completion SHELL` | Prints a shell completion script for bash, zsh, fish or powershell. |
| `rex-agents help [COMMAND]` | Prints the usage of rex-agents or of one command, the same as `--help`. |

Every listing takes `--json`.

In text output, control and formatting characters in pane text, labels and
replies from other machines are printed as spaces. `--json` keeps them. Control
characters are removed from screen text in every output form.

After `interrupt` with no PROMPT, entries already queued for the agent and its
mail wake line are typed once it rests: it does not hold an agent whose queue
is not empty. With PROMPT, PROMPT is typed before them. Unread mail stays unread, and `interrupt` does
not announce it again: mail the agent was already told of gets no new wake
line, so the work it stopped is not started again.

### States

| State | Meaning | Typed into? |
|---|---|---|
| `idle` | Ready, with no turn yet or after Esc. | Yes, after `timing.rest` at rest. |
| `working` | A turn is running. | No. |
| `done` | The turn has finished. | Yes, after `timing.rest` at rest. |
| `blocked` | Waiting on a permission prompt, a trust dialog or a login screen. | Never. |
| `error` | The harness reported an error. | Never. |
| `unknown` | The pane reports no state, or the program that reported one has gone. | Never. |

`wait-for` also accepts `needs_input`, which means `blocked`, and `errored`,
which means `error`. `states.aliases` sets both.

Nothing is typed while the input box holds a draft: text that a person typed
and did not send. Nor is anything typed while no input box is found on the
screen of a harness whose config says how to read one. A queued entry that was
typed but not taken within `timing.stall_window` becomes `stalled`. A stalled
entry is never typed again, and it holds back the queue behind it. Its queuer
gets mail about it, and you release it with `queue rm`.

### Waiting for a queued prompt

`queue` returns as soon as the entry is stored. `queue --wait` queues the
prompt and then waits for the turn it starts:

```sh
rex-agents queue -w worker --wait --timeout 120000 "Reply with the single word OK."
```

It prints `queued q2 for block:…` first, then the state the pane ended in. A
`wait-for agent-state --until done` would not do here: it says what the pane is
now, so it returns at once while the pane is still `done` from its last turn.
`queue --wait` counts only a state the pane reached after it took this prompt.

`--until` defaults to `states.turn_end` plus `needs_input` and `errored`: with
the default config, `done`, `blocked` and `error`. How the wait ends:

| What happened | Exit | Prints |
|---|---|---|
| The pane took the prompt, was seen working (or in any state not in `--until`), and then reached a state in `--until`. A wait started after the pane took the prompt counts any state reported after the typing. | 0 | the state |
| The pane took the prompt, and a later queued prompt was typed into it before any look saw this turn end | 0 | `states.turn_end_as` (`done` by default), standing for the turn's end; the watcher types only into a pane at rest, so the turn had ended. `--json` leaves out `kind` and `msg`. |
| The prompt is still queued and the pane is in a never-type state in `--until`, such as `blocked` | 0 | the state; `--json` says `"entry": "waiting"` (or `"delivering"`), because the queue cannot move until someone answers |
| The prompt stalled | 1 | `qN stalled: typed at T but not taken; …` |
| The prompt was removed with `queue rm` | 1 | `qN was removed before it was typed`, or `… after it was typed, before the pane took it` |
| The pane is gone | 1 | `pane X is gone` |
| No such entry | 1 | `no such queue entry` |
| `--timeout` passed | 2 | `timed out; qN is waiting`, or `timed out; the pane is working` |

`queue --wait` and `wait-for entry` read the state the pane reports, and do
not apply turn-end hooks as the watcher does. A pane whose harness keeps
reporting `working` after its turn, while a background command runs, ends the
wait only at `--timeout` (DESIGN.md section 6, the `wait-for entry` row).

After you answer a block, or once the pane takes a stalled prompt after all,
wait again for the same prompt with its id:

```sh
rex-agents wait-for entry q2 --timeout 120000
```

With `--json`, both print one object with `pane`, `entry` (`taken`, or
`waiting` or `delivering` while still queued), `state`, `kind` and `msg`;
`queue --wait` adds the entry `id`. With `-w worker@desktop` the prompt is
queued and waited for on desktop; `wait-for entry ID --host desktop` waits
again there.

### Agent flags

`start-agent` gives the harness the words after `--`, and only those. Without
`--`, it uses `agents.<name>.flags` from your config file. No flags are built
in.

```sh
rex-agents start-agent claude --name fix-login --cwd ~/src/app -- --permission-mode default
```

The `argv:` line that `start-agent` prints (`argv` with `--json`) is the command that ran.

### Permission prompts

Nothing answers a permission prompt by itself. Read the prompt, then choose:

```sh
rex-agents peek-prompt -w worker        # prints the options and: prompt 7a58f9fa8a82; choose with: …
rex-agents respond -w worker 1 --prompt 7a58f9fa8a82
```

Expect `pressed option 1: Yes`. If the prompt has changed since `peek-prompt`,
`respond` presses nothing and exits 1. Run `peek-prompt` again.

### Menus in Rex

Four actions for Rex's command palette, for doing the common things without
typing a command:

| Action | Name | What it does |
|---|---|---|
| Agents: Go to Agent… | `agents_go` | Lists the agents on every machine, waiting ones first, and goes to the one you pick. |
| Agents: Answer Prompt… | `agents_answer` | Shows a waiting agent's question, then its options, and presses the option you pick. If the question changed while the list was open, nothing is pressed and you are shown the new one. |
| Agents: Queue Prompt… | `agents_queue` | Queues what you type for the agent you pick. |
| Agents: Interrupt Agent… | `agents_interrupt` | Lists the working agents and stops the one you pick, as `interrupt` does with no PROMPT. |

Where a menu lists agents, each row has the agent's name and state, and under
them what it is doing, the session and the machine. The name is the pane's
label; when that is `shell` or the program's own name, it is the pane's title,
or else the tab's. Agents in one session on one machine that still share a
name are numbered `#1`, `#2` in the order their panes were made. What it is
doing is the first line of the agent's own message, left out when the message
is only `Done`, `Working` or `Allow TOOL?`. A session with no label is left
out.

To set them up:

1. Run `rex-agents menus install`. It writes `rex-agents.lua` beside Rex's
   `init.lua` (`~/.config/rex/` unless `REX_CONFIG` or `XDG_CONFIG_HOME` says
   otherwise), and never edits `init.lua`.
2. Add this line to `init.lua`:

   ```lua
   pcall(require, "rex-agents")
   ```

3. Run `rex config reload`.

No key is bound. To bind one, bind it to the action's name, for example
`rex.bind("alt+cmd+a", "agents_answer")`. A key bound to a Lua function cannot
open these lists.

You run `menus install` once. The file it writes loads the menus from
rex-agents each time Rex loads its config, so after an upgrade of rex-agents,
`rex config reload` or the next Rex start gives you the new menus. If they
cannot be loaded, the rest of your config still loads, and each menu says why
when you open it.

Run `menus install` again, and then `rex config reload`, when:

- `rex-agents` or `rex` moves: the file holds both paths.
- One of your `REX_AGENTS_*`, `XDG_CONFIG_HOME` or `XDG_STATE_HOME` variables
  changes. A menu does not run with your shell's environment, so the file holds
  them as they were when `menus install` ran. Run it from a shell that has the
  new value. Setting `host.name` in the config file, rather than with
  `REX_AGENTS_HOST_NAME`, avoids this for the name.

Agents on your other machines appear once they are in your Rex host list or `[hosts]` (section 4); none of the menus needs `host.name`.
What a menu needs on the other machine:

| Menu | On the other machine |
|---|---|
| Go to Agent, Answer Prompt | Rex only |
| Queue Prompt, Interrupt Agent | Rex and rex-agents, set up as in section 4 |

A machine that does not answer within `remote.list_timeout` is named in the
list's title, and the rest are listed.

Go to Agent switches straight to an agent on the machine whose session is in
front. To go to an agent on another machine than that, it asks the Rex app
through the agent's Rex server, which needs:

- **Remote Control** turned on in the Rex app, in its Settings under General.
  Only these jumps need it. It is off until you turn it on, and with it on the
  Rex app takes actions sent through a server it is connected to.
- A Rex app open on the machine the menu runs on, and connected to the agent's
  machine. On this machine's server that is the app on its local socket; on
  another, the app that reaches it over Tailscale from this machine.
- Only one such app. With two different ones, neither is asked.

When it cannot switch, it says why, and which machine, session and tab the
agent is in. From Rex for iOS, such a jump does not switch the phone: it says
where the agent is, or, if the machine the menu runs on has a Rex app open
itself, switches that app.

## 4. Several machines

An agent on one machine can start, queue to, mail, watch and close agents on
another machine. Mail comes back the same way. Do these steps on **each**
machine, in order. The example has two machines, `laptop` and `desktop`.

**1. Install on each machine** as section 2 shows: the binary, `service install`,
and the harnesses you will run there, logged in.

Check: on each machine, `rex-agents service status` prints a state, not
`not installed`.

**2. Name a machine only if another runs rex-agents 0.6.0 or older.** Each
machine knows the others by their Rex host id, so no name is needed. A
machine running 0.6.0 or older knows a machine only by the name it gives, so
while one does, give each machine it talks to a `host.name` equal to the label
that machine has for it, in the config file:

```toml
# laptop: ~/.config/rex-agents/config.toml
[host]
  name = "laptop"
```

Without it, a command to a 0.6.0 machine fails with
`desktop runs an older rex-agents; set host.name here to the label desktop has for this machine`.

A name is 1 to `limits.wake_name_len` characters of `A-Z a-z 0-9 . _ -`.
Names are compared ignoring case. `local` is reserved, in any letter case:
config load refuses it as `host.name` or a `[hosts]` key, with
`host.name "Local" is reserved: it names this machine's own panes`, and a
`rex hosts` label spelled that way is never taken for a machine. You
can set
`REX_AGENTS_HOST_NAME` instead of the config key. If you do, set it in the login
profile (step 4 explains why), and run `service install` again from a shell that
has it, because the unit copies the `REX_AGENTS_*` variables present at
install. The config file avoids both steps.

Check: `rex-agents config show | grep -A1 '^\[host\]'` prints the name.

**3. Restart the watcher** after setting a name, since it reads the config
only when it starts:

```sh
rex-agents service restart
```

A stopped watcher stays stopped and prints `not running; left stopped`; it
reads the new name when it next starts. That is the case on a fresh install,
since `service install` does not start it.

Check: `rex-agents service status` prints `active, …` (Linux) or `running, …`
(macOS) if the watcher was running, and an inactive or stopped state if it was
not. Either is fine.

**4. Make the harness and rex-agents findable on each machine that runs
agents.** The other machine's Rex server starts each command with no shell in
between. It gives the command the environment of your login shell, worked out
again for each command. For zsh that is `~/.zshenv`, `~/.zprofile` and
`~/.zlogin`, but never `~/.zshrc`, and not `~/.profile`. This holds on macOS
and Linux. A change to those files applies to the next command, with no Rex
restart. On Linux, the server's own environment, from the systemd user manager,
is the base that it starts from. The files that Rex reads for a bash login
shell have not been measured.

Three things are looked up on a machine, and they are not covered the same way:

| What runs | Who starts it | Found by |
|---|---|---|
| The harness | `start-agent`, sent from the other machine | The login `PATH`, or an absolute `agents.<name>.command` in this machine's config |
| `rex-agents receive` | The other machine, for every command and every mail it sends | The login `PATH`, or an absolute `hosts.<name>.program` in the **other** machine's config |
| `rex-agents` run by an agent: the wake line's command, its replies, its hooks | The agent, in its pane | The pane's `PATH`, which on this machine is the login `PATH` |

So a machine that runs agents must have rex-agents on its login `PATH`.
Absolute paths in the config cover only the first two rows: an agent whose
pane cannot find rex-agents cannot read its mail or reply. Absolute paths alone
are enough only on a machine that runs no agents and only receives commands
and mail.

To put them on the login `PATH`, do one of these on each machine:

1. **Recommended:** add their directories to `PATH` in the login profile,
   `~/.zprofile` for zsh. Find each directory with
   `dirname "$(command -v claude)"` and `dirname "$(command -v rex-agents)"` in
   your usual shell, then add a line such as
   `export PATH="$HOME/go/bin:$HOME/.local/bin:$PATH"`, with your directories.
   This also covers the other tools that a task runs.
2. Make symlinks to both in a directory that is already on the login `PATH`.

If `command -v` prints a version manager's shim, the shim must also work from
the login environment; the check in step 6 tells you.

Check: step 6, which runs from the other machine once step 5 is done.

**5. Add every machine you will contact** to each machine's Rex host list.

First, each machine's Rex server must accept connections from the others.
rex-agents does not set that up. Rex's own commands do, and their help is the
reference: `rex server tailscale --help` serves a Rex server over a tailnet,
and an `ssh://HOST` endpoint reaches one over SSH. Before going on, run this on
laptop:

```sh
rex -S ENDPOINT ls
```

ENDPOINT is how laptop reaches desktop's Rex server, in any form that
`rex -S` accepts (`rex hosts add --help`: "An endpoint takes the same forms as
--server"). Expect desktop's session list. Do the same from desktop toward
laptop. Use the ENDPOINT that worked in the next commands.

Then add each other machine under any label. The examples use each machine's
own name. On laptop:

```sh
rex hosts add desktop ENDPOINT
```

On desktop:

```sh
rex hosts add laptop ENDPOINT
```

Both directions are needed. A worker on desktop mails its result back to
laptop, and laptop refuses a command from a machine that is not in its own
list.

**Homes.** `rex hosts add` writes to your Rex home, the server that keeps your
host list. `rex home` prints which one a machine follows: `home: this machine`
means it keeps its own list, so you add the labels on each machine as above.
Machines that follow one home share one list. Then each label is added once,
and each machine also sees a host labelled with its own name. rex-agents
knows a label that reaches this machine's own Rex server as this machine, so
that should not matter, but a shared home has not been measured with
rex-agents.

A machine reached through an `ssh://` endpoint, or one that needs its own
`program`, can instead get a `[hosts.<name>]` table in the config (section 7).
`ssh://` endpoints have not been measured with rex-agents.

Check: on each machine, `rex hosts list` shows the other's label, and
`rex hosts check LABEL` says `reachable`.

**6. Check, from each machine, that the other can run the harness and
rex-agents.** Run this **from the other machine**. Run on the machine itself,
the check sees your interactive shell's environment and passes even when a
remote command would fail. From laptop:

```sh
rex -S desktop run -s rex-agents --focus=false --wait -- sh -c 'command -v claude || exit 11; command -v rex-agents || exit 12'
```

It prints the id of the block it ran in, `block:…`.

- **Exit 0:** both are found. The block closes by itself.
- **`Error: exit status 11`:** desktop's login `PATH` has no `claude`.
- **`Error: exit status 12`:** it has no `rex-agents`.

A block whose command fails stays open in that session. It shows the paths
found before the failure, and nothing for the missing name. Read it, then
close it:

```sh
rex -S desktop block capture -s rex-agents -b block:… --trim
rex -S desktop block close -s rex-agents block:…
```

The check names the session `rex-agents` (`remote.session`). rex-agents makes
that session on its first call. Before then, make it yourself with
`rex -S desktop new rex-agents` if `rex -S desktop ls` does not list it.

On a machine that runs no agents and is reached through an absolute
`hosts.<name>.program`, check that path instead:
`rex -S desktop run -s rex-agents --focus=false --wait -- test -x /path/to/rex-agents`,
expecting exit 0.

Then, from laptop:

```sh
rex-agents list-agents --host desktop
```

Expect desktop's agent table, which may be only the header. Run
`rex-agents list-agents --host laptop` from desktop as well. Which other tools
a task needs depends on the task, not on this setup.

From then on, `rex-agents doctor` on each machine checks the connection to the
other: it runs `list-agents` there. It does not check the harness on that
machine's login `PATH` (the step 6 command does), or that machine's reach back
here (`rex hosts check` run there does).

### Using another machine

- **`--host HOST`** runs `start-agent`, `list-agents`, `queue ls`,
  `queue rm` and `wait-for entry` on HOST. HOST is a machine's name or its Rex
  `host_id`; an address that `rex hosts list` gives is no longer accepted. A
  name is turned into the machine's id once, when you type it. When the
  machine there is no longer the one with that id (its Rex state was reset,
  or the label now points elsewhere), a command given the old id fails with
  `NAME is now a different machine`, and a name goes to the machine it means
  now. A machine reached by two names is one machine and is listed once.
- **`-w PANE@HOST`** names a pane on HOST for every command that takes `-w`,
  except `read-agent-messages`: a mailbox is read on its own machine.
- **`start-agent --host HOST`** needs `--session`, a session on HOST, and
  `--cwd`, an absolute path on HOST. Without `--session` it is refused, and
  the refusal lists HOST's session labels.

```sh
rex-agents start-agent claude --host desktop --session work --name worker --cwd /home/you/src/app
rex-agents queue -w worker@desktop --wait --until done,needs_input --timeout 600000 "Read PLAN.md and mail me your plan."
```

A wait on another machine is sent in calls of at most `remote.wait_slice`. If
HOST stops answering, the wait ends with exit 4 within `remote.wait_slice` plus
`remote.timeout`: `no reply from HOST while waiting; it may be off the network`.
While HOST answers, a wait with no `--timeout` goes on waiting. Between two
calls nothing watches the pane, so a state that begins and ends within that
gap, one round trip, can be missed.

The worker replies with `-w orch@laptop`. A sender on another machine shows as
`label@host` in mail, wake lines and `queue ls`, and that text is the reply
address.

- **Config and flags are read where the command runs.** For a pane on desktop,
  that is desktop's config: its `agents.<name>.flags`, `agents.<name>.command`
  and timings. Flags after `--` pass through unchanged.
- **Output and exit status are the other machine's**, printed unchanged. Exit 4
  is new, and means that no reply came back, so the command may have run (see
  section 9).
- `--host` naming this machine is the same as leaving it out. `PANE@laptop` on
  laptop is a local pane. `--host local` is refused, and `PANE@local` is a
  local label; both errors say that `local` is reserved and means this
  machine. A local pane whose label itself ends in `@<a machine>` must be named
  by its id.

### Lending this machine's SSH agent

An agent on desktop that runs `git` over SSH uses desktop's SSH agent and keys.
To let it use this machine's agent instead, turn forwarding on in one of two
ways:

- **For every start on a machine:** list it in the config.

  ```toml
  [ssh_agent]
  hosts = ["desktop"]
  ```

  `start-agent --host desktop --forward-ssh-agent=false` skips one start.
- **For one start:** add `--forward-ssh-agent` to `start-agent --host desktop`.

Once the agent is ready, `start-agent` asks desktop's Rex for the forwards of
the new pane's session. If no SSH agent forward is listed, it starts
`rex-agents forward-ssh-agent --host desktop -w PANE` in a new pane of the tab
labelled `ssh-agent@desktop` in your own Rex session, without taking focus.
The tab is made if it is missing, so starts for several sessions on desktop
share it, one pane each. It prints one line to stderr: the tab it started the
forward in, that the agent was already forwarded, or, when you are not in a Rex
pane or the pane could not be opened, the command to run by hand. Its stdout
and exit status do not change. With forwarding on, the text output is printed
by this machine's rex-agents from desktop's `--json` result, so it can differ
from desktop's own when the two run different versions; `--json` output and
the exit status are desktop's.

**A forward stays up until you close its pane**, or its tab, which stops
every forward in that tab, or until Rex ends it, for example when another
forward to that session replaces it. Closing the agent's pane does not stop it.
If rex-agents is killed outright (SIGKILL), the forward stays up with nothing
left to stop it: close it with `rex -S SERVER forward close -s SESSION ID`,
taking the id from `rex -S SERVER forward ls -s SESSION`.

The command the tab runs can also be run by hand:

```sh
rex-agents forward-ssh-agent --host desktop
```

This wraps `rex forward ssh-agent`. Every terminal in the `remote.session`
session on desktop, or in the session of the pane `-w PANE` names there, then
uses this machine's agent, including terminals already open. `--agent PATH`
lends another socket, such as gpg-agent's. The command runs in the foreground
until you press Ctrl-C, and the terminals go back to desktop's own agent.
`rex -S SERVER forward ls -s SESSION`, with the session id the command
prints, shows the forward while it runs. In these commands SERVER is
`hosts.desktop.server` when the config sets it, and `desktop` otherwise.

Anyone who can act as your account on desktop can use your agent while it
runs, as with `ssh -A`. They cannot read your keys.

## 5. Adding and removing a machine

### Adding a third machine

1. Install on it, with the harnesses (section 2). Check: `service status`
   prints a state, not `not installed`.
2. Only if a machine it will contact runs rex-agents 0.6.0 or older, give it
   a `host.name` (section 4, step 2), then run `rex-agents service restart`.
   A watcher that is not running prints `not running; left stopped`, which is
   fine.
3. Put the harness and rex-agents on its login `PATH` (section 4, step 4).
4. On the new machine, `rex hosts add` every machine it will contact. Check:
   `rex hosts check LABEL` says `reachable` for each.
5. On every machine it will contact, `rex hosts add` the new machine. Without
   that entry, those machines refuse its commands and cannot send its mail back.
   Check: the same `rex hosts check`, run there.
6. From each of those machines, run the step 6 check against the new machine,
   and from the new machine run it against each of them. Check: exit 0 each
   time, and `rex-agents list-agents --host NEW` prints a table. Then run
   `rex-agents doctor` on each machine: it reports each connection.

### Removing a machine

1. If it is still reachable, close its agents:
   `rex-agents close-window -w PANE@HOST` for each pane that
   `rex-agents list-agents --host HOST` lists. If it is already gone, skip this
   step; its panes go with it.
2. On each other machine, run `rex-agents outbox ls`. Mail listed for HOST is
   still waiting to be delivered. If HOST is reachable and you want that mail
   delivered, wait until `outbox ls` no longer lists it. Otherwise go on: once
   the label is removed, the watcher refuses that mail in its next round, and
   each sender gets an `undelivered:` notice.
3. On each other machine, `rex hosts remove HOST`, and delete any
   `[hosts.HOST]` table from its config. Where the Rex app runs, remove HOST
   in the app as well: a running app puts back an entry that
   `rex hosts remove` took out. Check: `rex hosts list` no longer shows HOST,
   also a minute later, and `rex-agents list-agents --host HOST` fails with
   `HOST is not in [hosts] or in rex hosts list; …`.
4. To stop using the removed machine itself, uninstall rex-agents there
   (section 8).

## 6. Held mail

`send-agent-message -w PANE@HOST` may find HOST unreachable, for example
asleep or off the network. It may also lose the reply. In those cases the mail
is **held** and retried, not failed:

- The sender sees `held for HOST: <reason>; retrying until <time>` and exit 0.
  Do not send the message again: the watcher delivers it once. A resend has a
  new id and would arrive twice.
- Mail for a machine known by its Rex host id is held by that id, so it still
  reaches that machine if its label changes. Only the background service of
  this version sends it: after an upgrade the message says so, and it goes
  only once `rex-agents service restart` has run.
- While anything is held for HOST, new mail for HOST is held behind it, so mail
  to one machine arrives in the order it was sent.
- The watcher retries each machine on its own. The first delay is
  `timing.outbox_retry`, and the delay doubles while the machine is away, up to
  `timing.outbox_retry_max`. A machine that answers resets the delay.
- A message held longer than `limits.outbox_keep` is dropped. A message that
  HOST refuses, because its pane is closed, for example, is not retried. Either
  way, the sender's pane gets mail with the subject `undelivered: <subject>`,
  saying why. When an attempt's outcome was unknown, the notice says that the
  message may have been delivered.
- At most `limits.outbox_messages` are held across all machines. Past that, a
  send fails at once and says why.
- Delivered mail shows the time it arrived, not the time it was sent.

```sh
rex-agents outbox ls
```

This lists held mail for each machine, oldest first, with the host id it is
held by (`-` for mail held by name), the id, target, subject, when the mail
was held, the attempts and the last error. It prints `nothing held` when
empty. It reads this machine only. There is no `outbox rm`.

**Before a downgrade**, empty the outbox (`rex-agents outbox ls` shows
`nothing held`): an older rex-agents does not see mail held by host id.

**What is not held.** Only mail is held. `queue`, `start-agent`, `respond`,
`interrupt`, `close-window` and the read commands fail if HOST cannot be reached, after
rex's connection timeout (about 10 s; see section 9). They are not retried: a
`respond` that fires minutes late is worse than one that fails.

## 7. Configuration reference

### The config file

**Where it is.** rex-agents reads one file, and the path is the same on macOS
and Linux:

1. `$REX_AGENTS_CONFIG`, if it is set. The file must then exist, or every
   command that reads the config fails with
   `read config <path>: … no such file or directory`.
2. Else `$XDG_CONFIG_HOME/rex-agents/config.toml`, if `XDG_CONFIG_HOME` is set
   to an absolute path.
3. Else `~/.config/rex-agents/config.toml`. This path is used on macOS too, never
   `~/Library`.

A missing file at path 2 or 3 is fine: the built-in defaults apply.

**Creating it.** rex-agents never writes a config file. Make it yourself:

```sh
mkdir -p ~/.config/rex-agents
$EDITOR ~/.config/rex-agents/config.toml
```

Start from one of the minimal files below. Or copy
[`docs/config.example.toml`](config.example.toml) from the repository: it has
every section and key, each commented with what it does, and all of them
commented out. A line that starts with `#` and no space is a setting, so
delete that `#` to use the setting. A line that starts with `# ` is a note.
The example file as shipped changes nothing.

**Format.** The file is TOML. Start it with `version = 1`; a file with a
version newer than the binary reads is refused. Each section is a table
(`[timing]`), and each agent or machine has its own table (`[agents.claude]`,
`[hosts.desktop]`). Durations are written as `500ms`, `5s`, `2m` or `72h`, and
sizes are in bytes. A key the tool does not know is an error, so a typo is
reported rather than ignored. For an agent, a key you set replaces only that
key: the harness keeps its built-in value for every other key.

**When a change applies.** Each command reads the file when it runs. The
watcher reads it only when it starts, so run `rex-agents service restart` after
you change the file.

### Where values come from

Each step overrides the one before:

1. The built-in defaults. `rex-agents config show --defaults` prints them.
2. The config file.
3. The environment (see below).
4. Command flags such as `--timeout` and `--session`, for that command only.

A machine reads only its own config: a command sent to another machine uses
that machine's file and environment.

### Environment variables

Any key can be set by a variable named `REX_AGENTS_` followed by the key's
path, upper-cased, with each `.` (and any other character that is not a letter
or a digit) written as `_`:

| Key | Variable |
|---|---|
| `timing.rest` | `REX_AGENTS_TIMING_REST=2s` |
| `host.name` | `REX_AGENTS_HOST_NAME=laptop` |
| `agents.claude.command` | `REX_AGENTS_AGENTS_CLAUDE_COMMAND=/opt/bin/claude` |
| `agents.claude.screen.prompt_line` | `REX_AGENTS_AGENTS_CLAUDE_SCREEN_PROMPT_LINE='^> '` |
| `states.aliases.needs_input` | `REX_AGENTS_STATES_ALIASES_NEEDS_INPUT=blocked,error` |

- A list is comma-separated, or a TOML array when it starts with `[`, as in
  `REX_AGENTS_SERVICE_AFTER='["rex.service"]'`. An empty value is an empty
  list.
- `agents.<name>.flags` and every `[hosts]` key are read from the file only.
  Setting them in the environment is an error, for example
  `REX_AGENTS_AGENTS_CLAUDE_FLAGS is not read from the environment: set it in config.toml`.
- A variable is read only for an agent that is built in, or a host that has a
  table in the file. A variable for any other agent or host is ignored without
  an error, so `REX_AGENTS_HOSTS_FOO_SERVER` for a machine with no
  `[hosts.foo]` table changes nothing.
- `REX_AGENTS_CONFIG` names the file, as above. It is not a key.

A variable applies only to the processes that see it:

- **The watcher** sees the `REX_AGENTS_*` variables (and `XDG_CONFIG_HOME`,
  `XDG_STATE_HOME`) that were set when you ran `rex-agents service install`. The
  unit copies them at install, so run `service install` again after you change
  them.
- **A pane that `start-agent` opens** gets the environment that its Rex server
  gives a new command, which is your login shell's (section 4, step 4), plus
  two things from the command that started it: its `REX_AGENTS_*` variables
  and its `PATH`. Measured with zsh on Linux:
  - A `REX_AGENTS_*` variable that your login startup files also set takes the
    login files' value, not the caller's.
  - The caller's `PATH` comes after the directories that the login files add.
    So the `rex-agents` an agent runs is the first one on that combined
    `PATH`, which need not be the binary that started the pane.
  - No other variable of the caller reaches the pane.
- **Commands sent from another machine** see that machine's login environment
  (section 4, step 4).

A setting that every process must see belongs in the file.

### Checking what is in effect

```sh
rex-agents config show              # the effective config: defaults, file and environment
rex-agents config show --defaults   # the built-in defaults only
```

`config show` prints the whole config as TOML. When the file or a variable is
wrong, it fails with an error that names the bad key, for example
`layout.split must be one of [right left above below], got "sideways"` or
`<path>: unknown keys: timing.rset`. Every command that reads the config fails
the same way, so run `config show` after each edit. `config show --defaults`,
`help` and `completion` do not read it. `hook` reads it, but prints the error
and exits 0, so that a bad config never blocks a harness.

### Minimal files

One machine, with Claude's permission mode set and its folder-trust dialog
answered in the panes rex-agents starts:

```toml
version = 1

[agents.claude]
  flags = ["--permission-mode", "default"]

[agents.claude.dialogs]
  trust = "accept"
```

Two machines. Each machine names itself, and nothing else is needed when each
has the other in its Rex host list (section 4):

```toml
# laptop: ~/.config/rex-agents/config.toml
version = 1

[host]
  name = "laptop"
```

```toml
# desktop: ~/.config/rex-agents/config.toml
version = 1

[host]
  name = "desktop"

# Only if claude is not on desktop's login PATH:
[agents.claude]
  command = ["/opt/claude/bin/claude"]
```

### Keys

Run `rex-agents config show --defaults` for each key's default value. The
tables below give the meaning.

**Top level and paths**

| Key | Meaning |
|---|---|
| `version` | The config schema version. A file newer than the binary is refused. |
| `paths.state_dir` | The state directory. Empty means `$XDG_STATE_HOME/rex-agents`, else `~/.local/state/rex-agents`. Give an absolute path, or one that starts with `~/`, which is your home directory. Config load refuses anything else: `paths.state_dir "st" must be an absolute path or start with ~/`. |
| `host.name` | Optional. This machine's name for itself, sent beside its Rex host id. Only a machine running rex-agents 0.6.0 or older needs it, set to the label that machine has for this one (section 4, step 2). Empty sends the host id alone. |

**`[rex]`: the local Rex server**

| Key | Meaning |
|---|---|
| `rex.binary` | The `rex` program. `service install` writes it into the unit as an absolute path. |
| `rex.call_timeout` | The bound on each call to the local Rex server. |
| `rex.reconnect_min` | The first wait before the watcher reconnects to a Rex server that has gone. |
| `rex.reconnect_max` | The longest wait between reconnect tries. |
| `rex.event_buffer` | How many Rex events can wait for the watcher. |
| `rex.event_line_bytes` | The longest event line read from `rex events`. |

**`[remote]` and `[hosts]`: other machines**

| Key | Meaning |
|---|---|
| `remote.program` | The command that runs rex-agents on the other machine, found on that machine's login `PATH`. |
| `remote.session` | The session label on the other machine that holds the short-lived blocks. |
| `remote.timeout` | The bound on one command sent to another machine. `start-agent` adds `timing.start_timeout`. A wait (`wait-for`, `queue --wait`) is sent in calls of at most `remote.wait_slice`, and each call adds its slice. |
| `remote.wait_slice` | The longest one call of a wait on another machine lasts. A wait whose HOST stops answering ends with exit 4 within this plus `remote.timeout`. At least `1ms`. |
| `remote.list_timeout` | The longest `list-agents --all-hosts`, and so the menus, waits for one other machine. All machines are read at once. |
| `ssh_agent.hosts` | Machines that `start-agent --host` lends this machine's SSH agent to, from a pane in a tab of the caller's session. Empty by default. `--forward-ssh-agent=false` skips one start ([Lending this machine's SSH agent](#lending-this-machines-ssh-agent)). |
| `hosts.<name>.server` | File only, and required in a `[hosts.<name>]` table, which is itself optional. How to reach machine `<name>`: anything that `rex -S` accepts, such as an address or `ssh://me@desktop` (`ssh://` not measured with rex-agents). It is used for any machine, not only `ssh://` ones, and it wins over a Rex host label of the same name. `<name>` is the name you type for that machine here; a machine running rex-agents 0.6.0 or older also needs it equal to that machine's `host.name`. |
| `hosts.<name>.program` | Optional. It replaces `remote.program` for that machine, for example with an absolute path. |

**`[layout]`**

| Key | Meaning |
|---|---|
| `layout.agents_tab` | The label of the tab that `start-agent` puts agents in. A tab you rename is still used until another has the label. The tab is created if it is missing. |
| `layout.split` | Where a new agent pane goes beside the last one: `right`, `left`, `above` or `below`. |

**`[timing]`**

| Key | Meaning |
|---|---|
| `timing.rest` | How long a pane must stay at rest before anything is typed. |
| `timing.mail_grace` | How long unread mail waits before a wake line, so that a burst gets one wake. |
| `timing.wake_gap` | The least time between two wake lines to one pane. |
| `timing.stall_window` | How long a typed entry has to be taken before it is marked stalled. |
| `timing.submit_delay` | The pause between typing text and pressing Enter. |
| `timing.start_timeout` | How long `start-agent` waits for an agent to be ready, or for a trust dialog to clear. |
| `timing.show_timeout` | The longest `focus-pane --show`, and so Go to Agent, takes to focus the pane and have the Rex app switch to it. |
| `timing.interrupt_timeout` | How long `interrupt` waits for the agent to rest after its interrupt key. |
| `timing.store_rescan` | How often the watcher rescans the state directory, as a backstop to file notices. |
| `timing.lock_retry` | How often a busy state-directory lock is retried. |
| `timing.poll` | How often polling loops look again: `start-agent`, `wait-for`, the watcher, trust-dialog answers and the service commands. The watcher looks at a pane held by a draft, or by a missing input box, after this long, then doubles the wait up to 4 s. A status event, a store change or a resync starts the waits again; deleting the draft does not. |
| `timing.hook_timeout` | The bound on one `rex-agents hook` call. |
| `timing.prune` | How often the watcher removes the files of closed panes. |
| `timing.shutdown_grace` | How long a stopping watcher lets a typing in flight finish. |
| `timing.error_retry` | The pause before a pane is tried again after an error. |
| `timing.outbox_retry` | The first delay between retry rounds for held mail. |
| `timing.outbox_retry_max` | The longest delay between those rounds. |

**`[limits]`**

| Key | Meaning |
|---|---|
| `limits.queue_entries` | The most entries in one pane's queue. |
| `limits.queue_entry_bytes` | The largest queued prompt. |
| `limits.mail_body_bytes` | The largest mail body. |
| `limits.mail_subject_bytes` | The longest mail subject. |
| `limits.hook_payload_bytes` | The most of a hook's payload that is read. |
| `limits.mail_keep_closed` | How long a closed pane's files are kept before pruning. |
| `limits.wake_max_senders` | The most sender names in one wake line. |
| `limits.wake_name_len` | The longest name, for a pane label in a wake line or for a machine name. |
| `limits.prompt_lines` | The most lines that `peek-prompt` prints. |
| `limits.remote_reply_bytes` | The most output that comes back from another machine. Longer output is cut, with a warning. |
| `limits.outbox_keep` | How long mail is held before it is dropped. Keep it under the other machine's `limits.mail_keep_closed`. |
| `limits.outbox_messages` | The most held messages across all machines. |

**`[states]`: how Rex's states are read**

| Key | Meaning |
|---|---|
| `states.rest` | The states that count as at rest. |
| `states.working` | The states that show a turn is running. |
| `states.turn_end` | The states that end a turn, as evidence that a typed prompt was taken. |
| `states.turn_end_as` | The state that a `working` pane counts as once its turn-end hook has fired. It must be in `states.rest`. |
| `states.never_type` | States that are never typed into. |
| `states.screen_blocked` | The state that is reported when the screen shows a trust or login dialog that Rex's state does not. |
| `states.aliases.needs_input` | The states that `wait-for … needs_input` stands for. |
| `states.aliases.errored` | The states that `wait-for … errored` stands for. |

**`[watcher]`**

| Key | Meaning |
|---|---|
| `watcher.type_into_generic` | Whether panes running a program with no adapter, which report state through Rex, are typed into. |
| `watcher.read_command` | The command named in the wake line. |

**`[service]`: the watcher's unit**

| Key | Meaning |
|---|---|
| `service.label` | The launchd job label. On Linux, its last dot-separated part plus `.service` is the unit name. |
| `service.unit_dir` | Where the unit file is written. A leading `~` is your home directory. |
| `service.lock_timeout` | How long a command that starts the watcher waits for the service lock. |
| `service.stop_margin` | Added to `timing.shutdown_grace` for the unit's stop timeout. |
| `service.restart_delay` | The pause before the service manager restarts a watcher that exited. |
| `service.start_limit_interval` | systemd's window for counting quick restarts. 0 never gives up. |
| `service.unload_timeout` | How long launchd is given to drop the old job when the unit changes. |
| `service.after` | The systemd units that the watcher starts after. |
| `service.wants` | The systemd units that the watcher pulls in. |
| `service.log_max_bytes` | On macOS, the size at which `watch.log` is moved to `watch.log.1`. |

**`[agents.<name>]`: each harness**

`<name>` is the word given to `start-agent`, and must be one of the built-in
agents: `claude`, `codex` and `omp`. A section for any other agent, such as one
left over from an agent that is no longer supported, is ignored whole, and
everything else keeps working; `rex-agents doctor` warns for it and names the
section to remove. A key that you set replaces only that key.

| Key | Meaning |
|---|---|
| `agents.<name>.app` | The app name that the harness reports to Rex. It picks the adapter. |
| `agents.<name>.command` | The command that starts the harness. Use an absolute path when it is not on the login `PATH`. |
| `agents.<name>.flags` | File only. The default flags when `start-agent` is given no `--`. |
| `agents.<name>.submit_delay` | Replaces `timing.submit_delay` for this harness. |
| `agents.<name>.interrupt_key` | The key that stops the harness's turn, for `interrupt`. Unset, its agents cannot be interrupted. Every built-in harness uses `escape`. |
| `agents.<name>.clear_input_keys` | The keys, sent in one call, that empty the harness's input box, for `interrupt` with a PROMPT. Unset, text left in the box stays and the prompt waits until the box is empty. Claude Code's are `escape escape` and omp's `ctrl+c`; Codex has none, since `ctrl+c` quits it when the box is already empty, and it leaves no text after an interrupt. |
| `agents.<name>.screen.not_logged_in` | Text that marks the login screen. |
| `agents.<name>.screen.prompt_line` | A regular expression that matches the input box's first line. |
| `agents.<name>.screen.trust_prompt` | Text that marks the folder-trust dialog. |
| `agents.<name>.screen.option_line` | A regular expression that matches one numbered option of a prompt. |
| `agents.<name>.screen.option_continue` | A regular expression that matches a line continuing an option's label. |
| `agents.<name>.screen.prompt_countdown` | A regular expression that matches text above a prompt's options that ticks while the prompt stays the same. The time of the pane's status record takes its place in the prompt's id, so set it only for a harness that keeps that time while a prompt waits. |
| `agents.<name>.screen.faint_input` | Whether faint text in the input box is a suggestion, not typed text. |
| `agents.<name>.screen.placeholder_colors` | The colours in the input box that are not typed text. Any other colour counts as a draft. |
| `agents.<name>.screen.input_continue` | A regular expression that matches a line continuing a multi-line draft. |
| `agents.<name>.dialogs.trust` | `"accept"` answers the folder-trust dialog in panes that rex-agents started. Anything else leaves the dialog for a person. |
| `agents.<name>.dialogs.trust_keys` | The keys that choose "trust". |
| `agents.<name>.dialogs.trust_record_msg` | A regular expression that the pane's Rex status message must match for the screen to count as the trust dialog. |
| `agents.<name>.dialogs.trust_record_id` | The same, for the status record's id. |
| `agents.<name>.dialogs.option_keys` | The keys that choose option `{n}` for `respond`. |
| `agents.<name>.hooks.turn_end` | The hook events that end this harness's turn. |

The `screen` and `dialogs` values describe each harness's screens and are
recorded from the real harnesses. Change them only when a harness update breaks
them.

## 8. Managing it

### Upgrade

```sh
go install github.com/lapierrejl/rex-agents/cmd/rex-agents@latest
rex-agents service restart
```

The unit names the program by its path, which an upgrade does not change, so
the running watcher keeps the old binary until you restart it. Until then,
`queue --wait` and `wait-for entry` can fail with
`qN left the queue with no record`.
`rex-agents --version` prints the installed version.

On several machines, upgrade each machine. Every machine must run a version
that has the `receive` command, which commands from other machines call. A
machine whose rex-agents lacks it answers with
`no reply from HOST: rex exited N: …` (exit 1); upgrade that machine. While a
machine still runs 0.6.0, the others need a `host.name` (section 4, step 2).

### The service

| Command | Does |
|---|---|
| `rex-agents service install [--program PATH]` | Writes the unit. Running it again changes nothing if the unit is the same. If the unit changed, it is rewritten and a running watcher is restarted onto it. |
| `rex-agents service start` | Starts the watcher if it is installed and not running. |
| `rex-agents service status` | Says whether the watcher is installed and running, and prints the unit path (section 2 shows the forms). |
| `rex-agents service stop` | Stops the watcher until the next start. The next `start-agent`, `queue` or `send-agent-message` starts it again. |
| `rex-agents service restart` | Restarts a running watcher on the current binary. A stopped watcher stays stopped. |
| `rex-agents service uninstall` | Stops the watcher and removes the unit. |

### Logs and state

- **Watcher log:** on Linux, `journalctl --user -u UNIT`, where UNIT is the
  file name on the `unit:` line that `service install` printed (with the
  built-in `service.label`, `rex-agents.service`). On macOS, `watch.log` in
  the state directory.
- **State directory:** `paths.state_dir` if you set it, else
  `$XDG_STATE_HOME/rex-agents`, else `~/.local/state/rex-agents`.
  `config show` prints `state_dir = ""` when you did not set it.
  `panes/local/` holds a directory for each pane, with its `mail.json`,
  `queue.json` and `marks.json`. `outbox/` holds held mail, one file for each
  machine. `audit.jsonl` has a line for every typing, hold and delivery.

### Reset state safely

1. Find the agents with `rex-agents list-agents`, and let them finish or close
   them with `rex-agents close-window -w PANE`. Then run
   `rex-agents service stop`. A `start-agent`, `queue` or `send-agent-message`
   starts the watcher again, so run none until step 4.
2. Check what you would lose: `rex-agents queue ls` and `rex-agents outbox ls`.
3. Move the state directory aside rather than deleting it. With the built-in
   location:

   ```sh
   d="${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents"
   mv "$d" "$d.old"
   ```

   Use your `paths.state_dir` for `d` if you set one.
4. `rex-agents service start`.

Panes still open keep running. Their queues, mail and held mail are gone, and
panes that you started before the reset no longer have their trust dialogs
answered for them.

### Uninstall

```sh
rex-agents service uninstall
bin=$(go env GOBIN); [ -n "$bin" ] || bin="$(go env GOPATH)/bin"
ls -l "$bin/rex-agents"      # the file that go install wrote
rm "$bin/rex-agents"
```

Remove the binary that `go install` wrote, as above, not whatever
`command -v rex-agents` prints: with a version manager, that is the manager's
shim, and the manager's own uninstall command is the way to remove it.

Then remove the hooks you added (section 2), and, if you no longer want them,
the config file and the state directory. On several machines, also do the
"Removing a machine" steps in section 5 on the others.

rex-agents leaves alone what the harnesses record for themselves: the folders
you trusted, in each harness's own settings, and their transcripts (for Claude
Code, `~/.claude.json` and `~/.claude/projects/`). Remove those through the
harness if you want them gone.

### Try a build beside an existing install

You can run a second rex-agents, for example a build from a checkout, beside
the one you use, on the same Rex server. Give it its own binary, config, state
directory, service label and Rex session. First unset any `REX_AGENTS_*`
variable your shell has (`env | grep REX_AGENTS_` lists them). Then, in the
checkout:

```sh
mkdir -p /tmp/ra-try/bin
go build -o /tmp/ra-try/bin/rex-agents ./cmd/rex-agents
printf '%s\n' 'version = 1' '[paths]' '  state_dir = "/tmp/ra-try/state"' \
  '[service]' '  label = "com.example.ra-try"' > /tmp/ra-try/config.toml
export REX_AGENTS_CONFIG=/tmp/ra-try/config.toml PATH="/tmp/ra-try/bin:$PATH"
rex new ra-try
rex-agents service install
rex-agents start-agent claude --name try --cwd /tmp/ra-check --session ra-try
```

`service install` prints `program: /tmp/ra-try/bin/rex-agents (found on PATH)`
and a unit named after the label's last part, `ra-try.service` on Linux. The
unit copies `REX_AGENTS_CONFIG`, so that watcher uses the trial config. Each
watcher types only into panes that have mail or queued prompts in its own
state directory, and answers trust dialogs only for panes that its own
`start-agent` started, so the two do not act on each other's panes.
`--session` puts the trial agents in the `ra-try` session, also when you run
`start-agent` from a pane of another session.

Two limits come from how a pane gets its environment (section 7,
[Environment variables](#environment-variables)):

- A `REX_AGENTS_*` variable that your login profile sets wins in the trial
  panes over the one you exported.
- An agent in a trial pane runs the first `rex-agents` on its `PATH`, which is
  usually the installed one, still reading the trial config through
  `REX_AGENTS_CONFIG`. For its wake line to name the trial build, set
  `watcher.read_command` in the trial config to the trial binary's absolute
  path.

To remove the trial:

```sh
rex-agents service uninstall
rex session kill ra-try
rm -r /tmp/ra-try
unset REX_AGENTS_CONFIG
```

## 9. Troubleshooting

Run `rex-agents doctor` first. It checks this machine and the connection to each other machine, and prints the fix for what it finds.

| Symptom | Cause | Fix |
|---|---|---|
| `desktop is not in [hosts] or in rex hosts list; add it with rex hosts add desktop ENDPOINT` | This machine has no label for desktop. | Run `rex hosts add desktop ENDPOINT` here, under any label. |
| `no such pane: "worker@desktop" (desktop is not a known machine: not in [hosts] or in rex hosts list)`, from `send-agent-message` too | The same. Without a known machine, `worker@desktop` is read as a local label, and no local pane has it. | As above. |
| `--host local: local is reserved: it means this machine; leave --host out`, or `no such pane: "worker@local" (local is reserved: it means this machine; leave out @local)` | `local`, in any letter case, names this machine and cannot be added as a host. | Leave out `--host` or `@local`, or use this machine's own `host.name`. |
| `desktop runs an older rex-agents; set host.name here to the label desktop has for this machine` | desktop runs rex-agents 0.6.0 or older, which knows a sender only by its name, and this machine has none. | Set `host.name` (section 4, step 2), then run `rex-agents service restart`; or upgrade desktop. |
| `this machine has no Rex host id (Rex has no state directory) and no host.name; set host.name` | This machine's Rex server gives no host id, so it can say who it is only by a name. | Set `host.name` (section 4, step 2), then run `rex-agents service restart`. |
| Mail is held with `no listed machine has answered here with its host id` | desktop has laptop in its list but could not read laptop's host id, for example because it could not reach laptop at that moment. | Nothing to do: the watcher tries again until `limits.outbox_keep`. If it lasts, run `rex hosts check` on desktop with its label for laptop. |
| Mail from desktop never arrives, or desktop's commands to laptop are refused with `"desktop" is not a host in [hosts] or in rex hosts list, so a reply could not reach it` | laptop has no label for desktop. Each machine needs the other in its own list. | On laptop, run `rex hosts add desktop ENDPOINT`. |
| Exit 4: `no reply from desktop; the command may have run` | The command was sent, but its reply was lost. | Check before you repeat it: `list-agents --host desktop`, `queue ls -w PANE@desktop` or `capture-pane`. Mail is held, not lost (section 6). |
| Exit 1 after about 10 s: `no reply from desktop: rex exited 4: host "desktop" could not be reached` | desktop is asleep, off the network or unreachable from here. `rex -S` waits for rex's own connect timeout, then fails. | Run `rex hosts check desktop`. Wake the machine or bring it back on the network. Held mail is delivered once desktop is back. |
| `rex-agents not found on desktop (hosts.desktop.program)` | rex-agents is not on desktop's login `PATH`. | Section 4, step 4: the login profile, or `hosts.desktop.program` as an absolute path. Check with the step 6 command. |
| `start-agent` ends `timeout` after `timing.start_timeout`, and the pane stays open showing `command not found` | The harness is not on the login `PATH` of the machine that runs it. A harness command that fails leaves its pane open with the error. | The same fix, with `agents.<name>.command` set on the machine that runs the agent. Close the pane with `close-window`. |
| `start-agent` ends `exited` (exit 1), and no pane is left | The harness command ended at once and successfully, for example a wrapper or an `agents.<name>.command` that prints and exits; Rex closes a pane whose command exits 0. Or the pane was closed while `start-agent` waited. | Run the same command by hand in a pane on that machine and see what it prints. |
| `session target default is ambiguous: multiple sessions are available` (exit 3) from a hand-run `rex run` or `rex -S HOST run` | That machine has more than one session, and the command named none. | Add `-s rex-agents`, or another session label, as the step 6 check does. |
| `session target … is ambiguous` (exit 3), from the step 6 check or a cross-machine command | HOST has two sessions labelled `rex-agents`. Two first calls at the same time can make two. | `rex -S HOST ls` lists them. Remove the extra one with `rex -S HOST session kill ID`, using its id. |
| Blocks pile up in HOST's `rex-agents` session | A caller killed in the middle of a command leaves its block, and the command in it runs on. Nothing sweeps them. | When no machine is sending HOST a command, `rex -S HOST session kill rex-agents` removes the session and every leftover. rex-agents makes it again on its next call. |
| Commands from laptop to desktop work, but desktop's mail back is held, or `rex hosts check laptop` on desktop says `not reachable from here` | The two machines are on different networks, and laptop's endpoint is reachable only one way. | Give each label an endpoint that the other machine can reach, such as both machines on one tailnet, and run `rex hosts check` from each side. |
| `outbox ls` lists mail, and senders saw `held for HOST: …` | HOST was unreachable when the mail was sent. | Nothing to do: the watcher retries until `limits.outbox_keep`. Check `rex hosts check HOST`. Do not send the mail again. |
| You stopped a Rex server to test held mail, and it answers again seconds later | A service manager keeps the Rex server running: on macOS a launchd job restarted it about 12 s after `rex server stop`. Stopping it does not last. | To make a machine unreachable, take it off the network. |
| git in an agent on the other machine hangs on `Enter passphrase`, or fails with `Permission denied (publickey)` | Each Rex terminal has its own `SSH_AUTH_SOCK`. It leads to the SSH agent of the machine that the Rex server runs on, so a remote agent's git uses that machine's agent and keys. | Load a key in that machine's SSH agent, or use an HTTPS credential there. Or lend it this machine's agent with `rex-agents forward-ssh-agent --host HOST` ([Lending this machine's SSH agent](#lending-this-machines-ssh-agent)); every program in that session can then use your keys. |
| `ssh-add -l` fails in every Rex terminal, new ones included, with `Error connecting to agent: No such file or directory`, often after Rex Server updated itself | Each terminal's `SSH_AUTH_SOCK` leads to a per-session socket that no longer exists, while the machine's own SSH agent still runs. A restart of the Rex app does not fix it. | In the terminal, on macOS run `export SSH_AUTH_SOCK=$(launchctl getenv SSH_AUTH_SOCK)`; on Linux run `export SSH_AUTH_SOCK=$(systemctl --user show-environment \| sed -n 's/^SSH_AUTH_SOCK=//p')`. `rex-agents doctor` reports this as `ssh-agent`. |
| A queued prompt stays `waiting` and mail gives no wake, though the agent is at rest | No input box was found on the pane's screen, so nothing is typed. | Run `rex-agents peek-input -w PANE`: it says `no input box found`. Bring the harness back to its input box. |
| A queued prompt sits in the input box and `queue ls` says `stalled` | The agent did not take it within `timing.stall_window`. | Look at the pane with `capture-pane`. Send or clear the text in the pane, then run `queue rm ID` to let the queue continue. |
| Nothing is delivered, and `service status` says `not installed` or inactive | The watcher is not running. | Run `rex-agents service install`, then `rex-agents service start`. |
| Nothing is delivered to a Claude, Codex or omp agent while it runs a background command | Without the turn-end hook, it still reports `working`. | Install its hooks (section 2). |
| `start-agent` returns `trust_prompt` | The folder-trust dialog is shown, and `dialogs.trust` is not `"accept"`. | Answer the dialog in the pane, or set `agents.<name>.dialogs.trust = "accept"` (section 2, the check). |
| `wait-for agent-state … --until done` returns at once after a `queue`, before the prompt ran | The pane was still `done` from its previous turn. | Use `queue --wait`, or `wait-for entry ID` ([Waiting for a queued prompt](#waiting-for-a-queued-prompt)). |
| Exit 1: `qN left the queue with no record; the watcher may be an older rex-agents: restart it with rex-agents service restart` | The watcher still runs the binary from before an upgrade. It keeps no record of how an entry left the queue, and drops the records it finds. | Run `rex-agents service restart` after every upgrade (section 8). Check the prompt with `capture-pane`. |
| Exit 4: `no reply from desktop while waiting; it may be off the network` | A wait on desktop got no reply within `remote.wait_slice` plus `remote.timeout`. | Run `rex hosts check desktop`. Once it answers, `wait-for entry ID --host desktop` waits again for a queued prompt. |
| `no reply from HOST: rex exited N: …` (exit 1) | HOST's rex-agents is too old to have `receive`, or failed before replying. | Upgrade rex-agents on HOST (section 8). |
| `start-agent` returns `not_logged_in` | The harness is not logged in on that machine. | Log in by hand in a pane on that machine. |
