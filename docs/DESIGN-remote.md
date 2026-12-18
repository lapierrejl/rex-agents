# rex-agents across machines

`docs/DESIGN.md` is the contract for one machine. This document lets an
orchestrator on one machine run a worker whose pane lives in another machine's
Rex server: start it, mail it, queue to it, watch it, answer its prompts and
close it, with mail coming back the same way. A machine with no `host.name`
set behaves exactly as `DESIGN.md` says.

## 1. What was measured (2026-12-15, Rex 1.0.1)

Over the tailnet, from the Linux host to the Mac's Rex server. Five rows were
then repeated from the Mac to the Linux host's server with the same result:
the connection, the exit status, the output, the argument and the long wait.
The end-to-end loop, the reply size and the `PATH` rows come from
`tests/live/remote.sh` and `tests/live/remote-reply.sh`, run both ways.

| Question | Answer | How it was checked |
|---|---|---|
| Can `rex -S` reach another machine with no `rex hosts` entry? | Yes. The server's tailnet name works as the `-S` value, with or without `https://`. The principal is `kind=tailscale`. | `rex -S NAME whoami --json`; `rex hosts list --json` showed `hosts: []` |
| Does a remote `run --wait` report the command's exit status? | Yes: it exited 7 for a child that exited 7, and 127 for a program that does not exist. | `rex -S NAME run -s S --json --wait -- sh -c '…; exit 7'`; `… -- no-such-program` |
| Does the command's output come back? | Not from `run`. With `--keep-open` the block stays, and `capture --trim --unwrap` returned a 700-character JSON line whole, escapes included. Without `--unwrap` the line is cut at the terminal width. | `capture … \| jq` |
| Does an argument survive the trip? | Yes. Text with `'`, `"`, `$` and a newline arrived byte for byte. | `capture --trim` of the block |
| What is `$REX_BLOCK` in the remote command? | The new throwaway block, not the caller's pane. | Same capture |
| Is anything left behind? | Without `--keep-open` the block is gone when the command exits. With it, the block stays until closed. | `capture` on the first exits 3, `not found` |
| Does `rex --timeout` cut a long `run --wait` short? | No. A 14 s command returned its own status under the default 10 s. | `… -- sh -c 'sleep 14; exit 5'` |
| Does a session made for these commands stay? | Yes. `rex new` gives it a shell tab, and it was still listed after every run block had exited. | `rex -S NAME ls --json` |
| How large a reply comes back whole? | A single 6,291,511-byte line did, from the Mac, in about 2 s: the reply for 1 MiB of control characters, the default `limits.remote_reply_bytes`, each escaped as `\u0001`. Earlier, 4,000,017 bytes in under 0.6 s. Rex keeps about 64 MiB of scrollback per terminal. | `tests/live/remote-reply.sh`; `capture --trim --unwrap \| jq` at 4 kB to 4 MB; `rex capture --help` |
| How is the block closed? | `rex block close -s S BLOCK` exits 0; closing it again exits 3. | Same, then `capture` exits 3 |
| What happens when the caller dies? | The remote command keeps running, whether `rex run --wait` got SIGTERM or SIGKILL. Closing its block ends it. | `pgrep` on the Mac before and after `block close` |
| Can two sessions share a label? | Yes, and then `-s LABEL` fails: exit 3, `session target … is ambiguous`. A session id still works. | `rex new L` twice, `run -s L` |
| How is a session removed? | `rex session kill ID` removes it and its blocks. `rex kill -s ID` did not. | `rex -S NAME ls --json` after each |
| Does the command start before `run --json --wait` writes `block_ids`? | Yes, by a little. On the Linux host's own server, the command's first line ran 0.7 to 1.8 ms before the creation result could be read, in five runs. `rex run --help` says only that `--wait` writes the result before it waits. So a `run` that fails with no `block_ids` read may already have started the command. | `rex run -s S --focus=false --json --wait --shell=none -- sh -c 'date +%s%N > f; sleep 1'`, each output line stamped as it was read, in a throwaway session removed after (2026-12-15) |
| Does a stopped Rex server on the Mac stay stopped? | No. After `rex server stop`, a new server instance answered about 12 s later with no one starting it: the server is a launchd job that keeps it running. So stopping the server does not make that machine unreachable for long; taking it off the network does. | `rex -S MAC server status --json` after a person ran `rex server stop` there: a new `instance_id`, `started_at` 12 s after the request to stop (2026-12-15) |
| What does a `run --wait` that holds its block do when the other machine's server stops? | It exits 4 with `server went away: … EOF` as the server goes, not at its deadline. Once the server is back, `capture` of that block exits 0: the block id outlives the restart. The first `ls` to the restarted server took 3.3 s, later ones about 0.13 s. | A `rex -S MAC run --keep-open --json --wait -- sleep 3600` from the Linux host across the stop above, then `capture -s S -b BLOCK` (2026-12-15) |
| Do a machine's Rex sessions come back after its server restarts? | Yes, with their labels; a run's own sessions were found by label afterwards and removed. | `rex -S MAC ls --json` after the restart above (2026-12-15) |
| How does `rex -S` fail while the other machine is off the network (M1)? | It hangs to rex's own connect timeout, then fails: `ls --json` and `run … --wait -- true` each exited 4 after 10.06 to 10.08 s with `host "mac-one" could not be reached`, in six calls. So each call to an unreachable machine costs about 10 s (`--timeout`, default 10s), and a held mail's attempt, which may make more than one call, ends at `remote.timeout`: the held send's call was ended there (`rex exited -1`). | From the Linux host, with the Mac's Wi-Fi turned off by a person, `tests/live/remote-outbox.sh` (2026-12-15) |
| What does a `run --wait` that holds its block do when the other machine leaves the network (M2)? | It does not return: still waiting 60 s after the machine stopped answering, when the run was ended. A stream already open is not bounded by `--timeout`; only the caller's deadline ends it, and the outcome is unknown. | The same run: a `run --keep-open --json --wait -- sleep 3600` open when the Wi-Fi went off (2026-12-15) |
| Does held mail reach a machine that was off the network? | Yes, once. The send was held; the watcher's retry failed while the machine was away; after 102 s off the network the next round delivered it, with one `mail_held` and one `mail_delivered` in the audit log and one copy in the inbox. The machine's sessions and panes were all still there. | The same run, which passed (2026-12-15) |
| Do calls at once in one session interfere? | No. Six at once each returned their own exit status and reply. | Six `run --wait`, `capture`, `block close` in parallel |
| Do events stream over `-S`? | Yes. | `rex -S NAME events --all --json` |
| Is `rex-agents` on the remote command's `PATH`? | Not on the Mac. `run` uses the login shell's environment, not its interactive startup files. | `command -v rex-agents` in the remote block |
| What else is missing from that `PATH`? | mise's tools on both machines, and on the Mac also `~/.local/bin`: from the other machine, `go` was not found on either, nor `claude` on the Mac, though all are installed. On such a machine `start-agent` needs `agents.<harness>.command` as an absolute path, as `hosts.<name>.program` already does for rex-agents. | `command -v go rex jq git claude` in a `rex -S NAME run` block. The Mac's `PATH` was `/opt/homebrew/bin:…:/usr/bin:/bin:…:/pkg/env/global/bin:…/Rex Server.app/Contents/MacOS`; the Linux host's, called from the Mac, `~/.local/bin:~/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:…` |
| Does a command run from the same machine see the same environment? | No. `rex -S` naming the machine's own server, from a shell on it, gave the block that shell's `PATH`, mise's tools included. Check a remote command's environment from the other machine. | The same `command -v` from the Linux host to its own server found `go` |
| Does the whole loop work across machines? | Yes, both ways. With the orchestrator on the Linux host and a Claude worker on the Mac, and again the other way round: `start-agent --host`, PLAN and DONE mail back to the orchestrator with a wake line and no body, a permission prompt read with `peek-prompt` and answered "No" with `respond`, no typing into a blocked pane, and `close-window`, all from the orchestrator's machine. Nothing was left on either machine. | `tests/live/remote.sh HOST` from each machine; on the Mac from a clone under its e2e root, with `REX_AGENTS_E2E_HOST_GO`, `REX_AGENTS_E2E_HOST_CLAUDE` and `REX_AGENTS_E2E_GO` naming what the login `PATH` lacked |
| When does a label added with `rex hosts add LABEL ENDPOINT` work? | At once: `rex -S LABEL` resolves it, matched ignoring case. | Measured on the Linux host, Rex 1.0.1 |
| What does `rex hosts list --json` give? | `.hosts[].host.label` and `.hosts[].host.endpoints`. Nothing marks a machine's own entry. | Same; read again on the Mac |
| What happens to an unknown label? | rex does not refuse it. It tries the label as a DNS name and exits 4, so rex-agents checks a label against the list itself. | Same |
| Do two machines share one host list? | Not measured. Each machine is its own Rex home today, so a label is added on each machine. | |
| Does a shell sit between the Rex server and a `run` command? | No, on either OS. The command's parent is `rex server run` itself, whose parent is launchd on the Mac and `systemd --user` on the Linux host. | From the other machine, `ps -o pid=,ppid=,args=` walked up from `$$` in a `rex -S NAME run --keep-open` block |
| Which startup files make a `run` block's environment? | zsh's login files, read for each new block: `~/.zshenv`, `~/.zprofile` and what it sources, `~/.zlogin`. Not `~/.profile`, on either OS; on the Linux host its `PATH` entries arrive only because the systemd user manager put them in the server's own environment. Same on the Mac and the Linux host. | From the other machine, `env` in a `run` block after a distinct `export` was appended to each of `~/.zshenv`, `~/.zprofile.local`, `~/.zlogin` and `~/.profile`: all but `~/.profile` showed; the lines were then removed and each file compared with its backup |
| Does a changed startup file need a Rex server restart? | No. The next block saw the change; both servers had been running for days. | The same marker test, with no restart |
| Does `rex new` on another machine switch a client there to the new session? | Rex cannot tell. While the run's sessions existed, the Mac app and a CLI client listed them in `session_ids`, beside every other session on the server; `rex client inspect` has no focused session. It needs a person watching. | `rex -S NAME client ls --json` every 2 s during a run |

Reading another machine's agents, from the Linux host (2026-12-17):

| What | mac-one, 4 agents | mac-two, 2 agents | the Linux host's own server, 3 agents |
|---|---|---|---|
| `list-agents` through `-S`, one `rex` call per fact | 3.8 to 5.0 s | 2.7 to 2.8 s | 0.57 to 0.59 s |
| `list-agents --host`, run by HOST's rex-agents | 1.5 to 1.8 s | 1.2 s | |
| One `rex do` Lua script reading every agent | 0.34 to 0.40 s | 0.19 to 0.25 s | 0.03 to 0.04 s |

So the second route reads a machine with one script.

Identifying a machine (2026-12-17, Rex 1.0.1, Linux; throwaway servers, and the
live ones read only):

| Question | Answer |
|---|---|
| What is `host_id`? | `rex api describe server.status`: "Identifies the machine and account the server runs as. Servers that see the same files report the same value. Left out when the server has no state directory." It is the file `host-id` in Rex's state directory, apart from `instance_id`, which changes at every start. |
| Does it survive a restart? | Yes. A moved state directory keeps it, a deleted one gets a new one, and a copied one gives the same id on a machine with another `/etc/machine-id`: two machines can share an id after a disk or home-directory copy. |
| Do two servers on one machine share it? | No: each has its own state directory and its own id. |
| Does the Rex app use it? | Yes: on mac-two the app keeps `lastHostID` and `lastInstanceID` for each server, and `lastHostID` equals that server's `host_id`. |
| Does `rex hosts list` know it? | Its `host_id` field is empty for entries added with `rex hosts add`, and the `id` there is the list entry's, not the machine's: one machine listed twice has two. A running Rex app can put back an entry `rex hosts remove` took out. |
| Can `rex do` read it? | Yes: `rex.call("server.status")` gives both ids, in the script that reads the panes, with no measurable cost (34.7 to 35.3 ms local, 304 to 289 ms and 341 to 328 ms on the Macs). In a menu action the same call answers for the server in front. |
| Can `-S` take an id? | No: it is taken as a DNS name, so an id always needs a route. |
| What does a script that checks the id, then finds or makes the session, do on another id? | Returns before making anything. |

Not measured:

- A login shell of bash: neither machine's login shell is bash.
- Any of this through an `ssh://` endpoint. No ssh route exists to the Mac
  (`rex -S ssh://HOST whoami` timed out after 8 s). Build step 6 measures it
  once a route exists.
- **M2, the rest.** What `capture` returns for a block whose run was cut off
  by the other machine leaving the network: the run that measured M2 was
  ended before its block id was recorded.
- **M3.** Whether a `run --wait` to the other machine can exit non-zero
  with no `block_ids` read after its command started there: make that
  machine unreachable while a run is starting, and look on that machine for
  the command's effect. One attempt did not catch it: of 13 runs, the one
  in flight when the Wi-Fi went off exited 4 with no block id, and its
  command had not run (2026-12-15). The outcome table already treats such
  a run as unknown (exit 4); M3 shows whether that case happens across
  machines.

## 2. Shape

Each machine keeps its own watcher, store, hooks and locks, exactly as now. A
pane's mail, queue and marks live on the machine that holds the pane, and only
that machine's watcher types into it.

One thing crosses machines: **a command for a pane on another machine runs on
that machine.** The caller hands its own command line to the other machine's
`rex-agents` through `rex -S`, and prints what comes back. Every command then
reads that machine's panes, store, config and adapters, takes its locks and
starts its watcher on demand, as it would if typed there.

```
machine A                                  machine B
queue -w worker@b "go ahead"
  ├─ rex -S <b> run --wait --keep-open ───▶ rex-agents receive … -- queue -w worker "go ahead"
  ├─ rex -S <b> capture --unwrap  ◀──────── one reply line: exit, stdout, stderr
  └─ rex -S <b> close the block
                                           B's watcher types into the worker pane
                                           worker: send-agent-message -w orch@a …
rex-agents receive … ◀──────────────────── the same three calls, from B to A
A's watcher wakes the orchestrator pane
```

rex-agents never opens a connection itself. The route is whatever `rex -S`
accepts: a Rex host label, a tailnet name or an `ssh://HOST` endpoint.
Supporting a new route is a config value, not code.

Two other shapes were rejected. One watcher driving remote panes through `-S`
splits the state: the harness hooks and `read-agent-messages` run on the remote
machine and need the store there. Reading remote panes through `-S` while
writing through the remote CLI means two mechanisms, and a prompt id computed
on one machine and checked on the other.

A second route exists for what a person does from a menu, and must work on a
machine that has Rex and no rex-agents: listing its agents (`list-agents
--all-hosts`), going to one (`focus-pane`) and answering one (`peek-prompt
--rex-only`, `respond --rex-only`). These run here and use only HOST's Rex,
through `rex -S`. The objection above does not apply: `--rex-only` computes the
prompt id on this machine and checks it on this machine, and keeps nothing on
the other. Its limits:

- It reads the panes with this machine's agent config, not HOST's.
- It shows no queue or unread count: those are in HOST's store.
- It takes this machine's dialog lock for the pane and not HOST's. Against
  HOST's own trust answerer only the re-read before the first key protects, and
  the gap after that read is one network round trip.

## 3. Addressing

- **A machine is its Rex `host_id`.** A name is what people read and type, and
  is turned into an id once, where it is typed, by asking only the route that
  name is, and a name that gives no answer is used by itself. When a route
  answers as another machine, a command given an id goes on to wherever that
  machine answers now and fails with "NAME is now a different machine" when no
  route does, and a name goes on to the machine it means now. HOST takes a
  name or a full id. A machine whose server gives no id is used by its name
  and route alone, as before.
  Two entries are one machine only once both answered the same read with the
  same `host_id` and the same `instance_id`. A `host_id` found with two
  instances (a disk copy), at two routes read apart, or equal to this
  machine's own with another instance, is used for none of them: each is used
  by its name and route alone. An id names the machine kept for it, from a
  read of one route or of all, until another route answers with it too, which
  makes both shared; a clone never read beside its original can therefore be
  taken for it. What was learned is kept in
  `machines.json`, which is a cache: deleting it costs one read. A route in it
  counts only while it is listed now with the endpoints it was recorded with.
- **A machine may have a name**, `host.name` in its config, which it gives
  with every forwarded command beside its own `host_id`. Only a machine
  running 0.6.0 or older needs it: it knows a sender by that name alone. A
  name, here or as a `[hosts]` key, is 1 to
  `limits.wake_name_len` characters of `[A-Za-z0-9._-]`, other than `local`
  in any case, which names a machine's own panes in its store; config load refuses any other,
  so a name is never altered when shown. With no name set, every command
  works between machines that give their ids; `receive` lets in a sender by
  its id or by a listed name, and never compares a claimed name with an
  empty own one.
- **Names ignore case** everywhere: `host.name`, `[hosts]` keys and Rex host
  labels.
- **The other machines are the labels in `rex hosts list`.** A machine added
  with `rex hosts add LABEL ENDPOINT` is reached by `rex -S LABEL`, running
  `remote.program`; a route is what `rex -S` is given, a `[hosts]` server or a
  label. A sender whose `host_id` names one listed machine here is known by
  it, whatever label it has here, and a reply goes to it by that id. A sender
  this machine cannot know by id still needs the label here to equal its
  `host.name`, or a reply cannot route: one that gives no id (an older
  rex-agents, or a server with no state directory), one whose id another
  machine here shares, and one whose id this machine has never read from a
  listed route. rex does not refuse an unknown
  label, so rex-agents checks a name against the list first. It reads the list
  for a name that is not a `[hosts]` key whose machine it already knows, and a
  failed read fails the command rather than taking the name as local. A label
  `[hosts]` would refuse as a key (`local` or not a valid name) is skipped; a
  label equal to this machine's own name is listed, shown by its id, and typed
  still means this machine. `receive` refuses a `--from-host` equal to this
  machine's own `host.name`, unless the sender's id names one listed machine.
- **A machine reached by two routes** (two labels, or a label and a `[hosts]`
  server) is one machine, shown by its `[hosts]` key, else its shortest label,
  then alphabetically. Its routes are tried in the order `[hosts]`, the one
  typed, the rest, one marked down last, and the next only after nothing ran on
  the one before. The `[hosts]` `program` is used on every route. Before a
  forwarded command, one script checks the server's `host_id` against the id the
  call wants and then finds or makes the session, so a route that now belongs
  to another machine runs nothing: the routes are read again, once. A name goes
  on with the machine it means now; an id goes on with wherever its machine
  answers now, under any label, and fails with "NAME is now a different
  machine" when no listed route answers with it. `--rex-only`, `focus-pane` and the SSH agent follow the same routes
  and the same rule.
- **`[hosts.<name>]` is an override**, needed only to reach an `ssh://` server
  or to give one machine its own `program`. An entry wins over a label of the
  same name. Its key must equal the other machine's `host.name`; config load
  refuses two keys that differ only by case, and a key equal to `host.name`.
- **A remote pane is written `PANE@HOST`** wherever `-w` is accepted. PANE is a
  full pane id, an id suffix or a label, resolved on HOST. The text is split at
  the last `@` only when what follows is this machine's own name, a `[hosts]`
  key, a Rex host label or an id; `PANE@<own name>` is the local pane. A local
  pane whose label ends in `@<a known machine>` must be addressed by its id. A
  listing's `target` is the pane and the machine's id when it has one.
- **Commands with no `-w`** take `--host HOST`: `start-agent`, `list-agents`,
  `queue ls`, `queue rm`.
- **Stored refs do not change.** A machine's own panes keep `Host = "local"` in
  its store, so no file moves. A host name appears only in a message's `from`
  and a queue entry's `by`: this machine's name for the sender when it was
  stored, with the sender's `host_id` beside it (`from.host_id`, `by_host_id`)
  when the sender was known by id. A message from another machine also keeps
  the name that machine gave for itself (`from.claimed`).
- **A sender on another machine is shown as `label@host`** in printed mail, the
  wake line and `queue ls`, and that text is the reply address. For a sender
  known by id, host is this machine's name for that machine now, read again
  when a label was renamed, else the name stored. `core` cleans the label and
  the host separately, each by the existing rule and `limits.wake_name_len`,
  then joins them, so a local sender's name is unchanged; a host that is the
  machine's full id is not cut, so it still names the machine when typed
  back.

## 4. Commands

| Command | For another machine |
|---|---|
| `send-agent-message -w PANE@HOST` | Runs on HOST. The sender is this machine's `$REX_BLOCK`, recorded there as `{host, host_id, pane, label}`: host is HOST's name for this machine, and host_id this machine's id when HOST knows it by id. |
| `queue -w PANE@HOST TEXT` | Runs on HOST, with `by` = `label@host`, or `@host` alone for a caller outside a pane, host being HOST's name for this machine, and `by_host_id` this machine's id when HOST knows it by id. |
| `queue -w PANE@HOST --wait TEXT` | Sends `queue --json` without `--wait` to HOST, reads the entry id, then sends `wait-for entry ID` to HOST. A HOST whose rex-agents refuses `--json` gives `HOST's rex-agents is too old for queue --wait`, exit 1. |
| `queue ls -w PANE@HOST`, `queue ls --host HOST`, `queue rm ID --host HOST`, `wait-for entry ID --host HOST` | Run on HOST. A HOST whose rex-agents has no `wait-for entry` refuses the `--timeout` each slice carries (`unknown flag: --timeout`, exit 1); that gives `HOST's rex-agents is too old for wait-for entry`, exit 1, here and in `queue --wait`. |
| `start-agent … --host HOST --session S` | Runs on HOST. `--session` is required, as for any caller outside a pane, and names a session on HOST; the refusal without it lists HOST's session labels, read through HOST's Rex, or only refuses when they cannot be read; `--cwd` is a path on HOST. Flags after `--` pass through; with none, HOST's configured flags apply. |
| `list-agents --host HOST` | Runs on HOST. Labels are printed as HOST knows them, without `@HOST`. |
| `wait-for agent-state`, `peek-input`, `capture-pane`, `close-window` with `-w PANE@HOST` | Run on HOST. |
| `interrupt` with `-w PANE@HOST` | Runs on HOST: it waits there for the agent to rest and queues the prompt in HOST's queue. |
| `peek-prompt`, `respond` with `-w PANE@HOST` | Run on HOST, unless `--rex-only` is given: then they run here, through HOST's Rex alone (section 2). |
| `focus-pane -w PANE@HOST` | Runs here, through HOST's Rex alone. With `--show`, when a session on HOST is in front (`--front`), the caller queues `session.select` itself. Otherwise HOST's Rex passes `session.select` to this machine's Rex app, which is a client of HOST and must have Remote Control on: the app connections whose `principal.node` is the node HOST's `server.whoami` gives for us. So going to an agent on HOST needs this machine's app connected to HOST, and HOST reached over Tailscale. |
| `list-agents --all-hosts` | Runs here: this machine's agents, then every other machine's through its Rex alone, all at once, each within `remote.list_timeout`. A machine that fails is reported and the rest are listed. It needs no `host.name`. |
| `read-agent-messages -w PANE@HOST` | Refused: a mailbox is read on its own machine. |
| `outbox ls [--json]` | Local only: it takes no `-w` or `--host` and is never forwarded. |

The caller prints the reply's output and error text unchanged and exits with
its status, so scripts and skills see what a local command would give them.

`--host HOST` is a machine's name or a full id; an address Rex gives for a
server is neither, and is not matched to a machine. An unknown HOST fails
before anything is sent:
`HOST is not in [hosts] or in rex hosts list; add it with rex hosts add HOST ENDPOINT`.
An id that two machines answer with names neither: `two machines share the id
ID`.
A `-w PANE@HOST` with an unknown HOST is a local label by the split rule; when
no local pane matches it, the error adds `(HOST is not a known machine: not in
[hosts] or in rex hosts list)`; `send-agent-message` then fails with that
error rather than `undeliverable`. `--host local` and `-w PANE@local` say that
`local` is reserved and means this machine.

New command, run only by another machine's rex-agents:

`receive [--from-host H] [--from-id X] [--from-pane P --from-label L] [--message-id ID] -- COMMAND…`

- H is the sender's `host.name`, left out when it has none, and X its
  `host_id`, read live from its own server for each call; at least one is
  given. A caller with neither makes no call:
  `this machine has no Rex host id (Rex has no state directory) and no host.name; set host.name`.
  A receive that predates `--from-id` refuses it before running anything,
  with exactly `unknown flag: --from-id`; a caller with a `host.name` then
  sends the same call once more without the id, so mail keeps its message id.
  A caller with none stops there:
  `HOST runs an older rex-agents; set host.name here to the label HOST has for this machine`.
- Runs COMMAND in the same process with `$REX_BLOCK` ignored, so it is a caller
  outside a pane. For `send-agent-message` and `queue`, the sender is this
  machine's name for it, X when it was let in by id, P and L.
- For `send-agent-message`, ID names the message. The caller makes a fresh
  random id for each send. A mailbox that already holds a message with that
  id from the same machine stores nothing and reports success, so sending the
  same message again is safe. The same machine is the same `host_id` when
  both copies have one, else a name one copy is known by, this machine's name
  for the sender or the H it claimed, equal to one the other is known by. So
  a retry that arrives by id after a first copy kept by name, or by name after
  a first copy kept by id, is stored once.
- COMMAND is one of the commands the table above runs on HOST. Anything else is refused,
  `receive` included.
- Who is let in, with or without a `host.name` here:

  | Case | Result |
  |---|---|
  | no X (an older rex-agents, or a server with no id) | by H, as before: refused when H is this machine's own name or not listed |
  | X is one listed machine's id, read by this machine from a route still listed | let in as that machine; H is ignored |
  | X is this machine's own id, or one that two listed machines share | by H, stored without an id; refused when H's route reaches this very server, or H is this machine's own name or not listed |
  | X is unheard (no listed route answered with it, and some gave no answer), and H is listed but its id cannot be read now | let in by H, stored without an id |
  | X is unheard or absent, and H is listed with a different id | refused: `"H" is another machine here` |
  | X is unheard, and H is not listed | refused with `no listed machine has answered here with its host id`, which a sending outbox takes as "try again later" |
  | X is absent (every listed route is known to be another machine), and H is not listed | refused, for good |

  Looking X up reads the cache, where a machine kept from any read is found
  by its id; an id that is not in it is asked of every listed route at once,
  each within `remote.list_timeout`, so a sender this machine cannot reach
  costs that on each command. Unheard and absent are
  `Directory.Whereabouts`'s classification (section 5). A sender that gives no id
  costs no read. The refusals of a listed name say why its id did not stand
  in for it, and every refusal of a name that is not this machine's own
  keeps the words `so a reply could not reach it`, which older callers read:
  `"H" is not a host in [hosts] or in rex hosts list, so a reply could not
  reach it`. A failed `rex hosts list` is refused with rex's error when H is
  not a `[hosts]` key.
- Prints exactly one line, a JSON object
  `{"rex_agents_reply": 1, "exit": N, "stdout": "…", "stderr": "…"}` with every
  non-ASCII and control character escaped, and exits 0. Output over
  `limits.remote_reply_bytes` is cut and `"truncated": true` is set.
- Every refusal above and every failure once `receive` has started, a config
  that does not load included, is still a reply line with a non-zero `exit`.

How the caller reads the outcome:

The rex `Peer` tells the cases apart by where the call stopped, never by
rex's error text:

| Where the call stopped | `Peer` error | What the caller does | Mail held? |
|---|---|---|---|
| A reply line came back | none | prints `stdout` and `stderr`, exits `exit` | no: a reply is final |
| No `run` was asked for: `ls` or `new` failed, or rex could not be started. Nothing ran | `ErrUnreachable`, with rex's status and error text | `no reply from HOST:` with rex's status and error text, exit 1 | yes |
| `run` ended with no `block_ids` read, whatever it exited with. `run` starts the command just before writing `block_ids`, so it may have run (section 1, M3) | `ErrUnknownOutcome` | `no reply from HOST; the command may have run`, exit 4 | yes: a retry carries the same id |
| Block made and read, no reply line, `run` exited 127 | `ErrNoProgram` | `rex-agents not found on HOST (hosts.HOST.program)`, exit 1 | no |
| Block made and read, no reply line, `run` exited otherwise non-zero | `NoReplyError`: HOST's rex-agents has no `receive`, or failed before replying | `no reply from HOST:` with rex's status and error text, exit 1 | no |
| Block made but its reply could not be read, `run` exited 0 with no reply line, or the deadline passed | `ErrUnknownOutcome` | `no reply from HOST; the command may have run`, exit 4 | yes |

A command other than `send-agent-message` is never retried or held; the
caller decides. `send-agent-message` is held as **Held mail** gives.

Exit 4 is new and means the outcome is unknown; it is not `wait-for`'s own
timeout, which stays 2 and arrives in a reply line.

**Deadline.** `remote.timeout` bounds one forwarded command. `start-agent`
adds this machine's `timing.start_timeout`. A wait (`wait-for agent-state`,
`wait-for entry`, the wait of `queue --wait`) is sent in calls of at most
`remote.wait_slice`, each with `--timeout` set to its slice, or to the time
left when that is less, and bounded by `remote.timeout` plus that slice. A
reply with exit 2 while time is left, or for a wait with no `--timeout`, sends
the next call, and its output is not shown; any other reply is printed. A call
with no reply ends the wait: `no reply from HOST while waiting; it may be off
the network`, exit 4. One long call would not end, since a `run --wait` already
open when HOST leaves the network does not return (section 1, M2). A wait with
no `--timeout` still waits for ever while HOST answers. Nothing watches the
pane between two calls, so a state shorter than that round trip can be
missed. An out-of-range
`--timeout` is sent unchanged in one call, for HOST to refuse. These calls are
not held to `rex.call_timeout`. The caller knows the deadline passed from its
own clock, never from `rex`'s exit status.

**Throwaway block.** Each call runs in the session labelled `remote.session`
on HOST with `--focus=false --keep-open` and the label `rex-agents-receive`.
The caller closes its own block, and no other, when it has read the reply,
when its deadline passes and when it is interrupted, which also ends a remote
`wait-for`. A caller killed outright leaves its block, and the command in it
runs on; nothing sweeps it, and `rex session kill` of that session on HOST
removes every leftover.

**The session.** The caller lists HOST's sessions, takes the one with that
label, the lowest id when there are several, and creates one when there is
none. It passes the session's id to every call, never the label, which Rex
refuses once two sessions share it. Two first calls at once may make two;
both keep working.

**Stall mail.** A stalled entry whose `by` names another machine mails that
pane through the same path, once per stall: to the machine with its
`by_host_id`, whatever label it has here now, else to the one the name after
its `@` finds through `Directory`, with or without a `host.name` here. When the lookup fails, the mail is
audited as failed and not sent to a local pane. The mail's text names the
stalled pane as `label@<this machine's host.name>`, or its host id when it
has none, and its commands,
`capture-pane -w label@<this machine>` and `queue ls` and `queue rm` with
`--host <this machine>`, name this machine by its own `host_id` when the
entry has a `by_host_id` or this machine has no `host.name`, so they work
whatever label the queuer gives this machine, and by `host.name` otherwise,
which an older rex-agents reads. It is
held as **Held mail** gives; the entry stays stalled either way.

**Held mail.** A `send-agent-message` for another machine is held, not
failed, when the call reaches nothing or its outcome is unknown: the rows of
the outcome table marked held. A reply line is final: exit 0 is delivered and
any other exit is a refusal, never retried, except the refusal `no listed
machine has answered here with its host id` (section 4, `receive`), which
ran nothing and is held and retried as an unreachable machine is, until
`limits.outbox_keep`. The first attempt goes to the
machine as the sender found it, by id and routes, so a reply to a machine
shown by its id is sent. Mail for a machine found by its host id is held by
that id, and a round finds the machine by it (`Directory.Whereabouts`): found,
it is sent there; shared by two machines, it is sent by the name it was
addressed by, as for a machine with no id; unheard, it is kept, since the
machine may be asleep; absent, it is given up. Mail for a machine with no id
is held by the name it was addressed by, and found again by that name; a name
that is a host id two machines now share, or whose kept machine now answers
as another, is given up.

- **Checks first.** The sender checks the subject and body against its own
  limits before anything else, so a message that cannot be sent is never held.
- **Where it is kept.** In the state dir, `outbox/by-id/<host_id>.json` for
  mail held by id, each entry with the name it was addressed by, and
  `outbox/<host>.json` for mail held by name, the file an older rex-agents
  reads and writes; it skips the `by-id` directory. Each file is oldest
  first, versioned like every other store file and written under the state
  dir's `.lock`. Each entry keeps the message id
  from the first attempt, never changed, so a retry of a message the other
  machine already stored is stored once there and counts as delivered; the
  target as addressed; the origin, subject and body; when it was held, the
  attempts, whether any attempt's outcome was unknown, and the last error.
- **Order.** While anything is held in a file, a new message for it is not
  sent directly: it is held behind the others, so one machine's mail arrives
  in the order it was sent. Mail held by id also waits, without a call, while
  any file held by a name that now means that machine holds mail, such as
  mail held by an older rex-agents; a round that only waited leaves the delay
  as it was. A message for a name with no id goes behind mail held by id
  that was addressed by the same name, in that file (the one whose message
  by that name was held last).
- **What the sender sees.** `held for HOST: <reason>; retrying until <time>`,
  exit 0, and the watcher is started. Exit 0 because a non-zero exit invites a
  resend, and a resend has a new id, so the message would arrive twice. Mail
  held by id adds that the background service sends it and, after an
  upgrade, only once `rex-agents service restart` has run: an older watcher
  does not read the `by-id` files.
- **Limit.** The outbox holds at most `limits.outbox_messages` messages across
  all machines. Past that a send fails at once and says why: exit 1, or exit 4
  when its one call's outcome was unknown, since that call may have delivered
  it.
- **Retry.** The watcher keeps one delay per outbox file. It starts at
  `timing.outbox_retry`, doubles after each round in which the machine was
  unreachable or the outcome unknown, and stops doubling at
  `timing.outbox_retry_max`. A round in which the machine answers at all, by
  delivering or refusing, resets it, even when a later message in the same
  round finds the machine gone. Each round tries the machine's oldest
  message, bounded by `remote.timeout`; one delivered or refused leaves the
  outbox and the next is tried in the same round; one unreachable or unknown
  is recorded and the machine waits for its next round. One sleeping machine
  never delays another's round. The delays live in memory and start again
  with the watcher.
- **Giving up.** A message held longer than `limits.outbox_keep` is dropped.
  A refused or dropped message is mailed to its sender's pane on this
  machine, from `PANE@HOST` as addressed so a reply goes to the intended pane,
  with the subject `undelivered: <subject>`. The body gives the destination,
  when it was held, the attempts and the last error, then the original body,
  cut to fit `limits.mail_body_bytes`. When any attempt's outcome was unknown
  it says the message may have been delivered: the first attempt may have
  stored it, and a retry after the pane closed was then refused. A sender
  pane that is gone gets nothing; a delivered message sends no notice. The
  notice is sent before the message leaves the outbox: one that fails for
  any other reason keeps the message, marked given up, and a later round
  sends the notice without calling the machine again.
- **Audit.** Each hold, delivery, refusal and drop is a line in `audit.jsonl`
  with the action `mail_held`, `mail_delivered`, `mail_refused` or
  `mail_dropped`, and the `host_id` of mail held by id. The give-up notice's
  sender carries that host id too.
- **Stall mail** to a queuer on another machine is held the same way. A
  refused or dropped stall mail is audited only, because no pane sent it.
- **`outbox ls [--json]`** prints, per destination machine, each held
  message's host id when it is held by one, id, target, subject, when it was
  held, the attempts and the last error. There is no `outbox rm`.
- **Downgrade.** A rex-agents older than the by-id outbox does not see mail
  held by id: empty the outbox before going back to one.
- **Sent time.** The receiving machine stamps `sent_at` when it stores the
  message, so held mail shows when it arrived; the original time is only in
  the give-up notice. `receive` gains no flag for it.
- **Keep time.** `limits.outbox_keep` should stay under the other machine's
  `limits.mail_keep_closed`, which bounds how long that machine remembers a
  message id.
- **Mail only.** `queue`, `start-agent`, `respond`, `interrupt`, `close-window` and the
  read commands still fail at once: a `respond` or `close-window` that fires
  minutes late is worse than one that fails.

**`forward-ssh-agent --host HOST [-w PANE]`** picks a session on HOST, the
one PANE is in or the `remote.session` one, and runs `rex -S SERVER forward
ssh-agent --session ID` in the foreground with the caller's terminal, SERVER
being `hosts.HOST.server` or HOST's label. It wraps Rex's command and keeps no
state: Rex stops and replaces the forward.
`start-agent --host HOST` with `--forward-ssh-agent`, or for a HOST in
`ssh_agent.hosts`, asks HOST for `--json` to learn the pane, prints the result
with this machine's build, and starts that command in a pane of the tab
`ssh-agent@HOST`, unless `rex -S SERVER forward ls` already lists an SSH agent
forward for the session.

## 5. Interfaces

```go
// core: pure.
type Target struct{ Host, Query, Unknown string }   // Host "" = this machine; Unknown = an @HOST naming no machine
func SplitHost(q string) (pane, host string, ok bool) // at the last @
func SenderName(label, host, hostID string, r Rules) string // "label" or "label@host"; a host equal to hostID is not cut
func (MailSummary) ShownBy(names func(ids []string) map[string]string) MailSummary // mail known by id under its name now

// config: pure. The [hosts] entries, then each label that could name a machine
// and no key already does; a label gives Host{Name: label, Server: label,
// Program: remote.program}. Which entries are one machine is not config's to say.
type Host struct{ Name, Server string; Program []string } // what the file and the host list say
func (Config) Entries(labels []string) []Host

// remote: the only way a command leaves the machine.
type Origin struct{ Host, ID, Pane, Label, MessageID string } // ID: the sender's host_id, "" when it gave none
type Reply struct{ Exit int; Stdout, Stderr string; Truncated bool }
// Dest is where one call goes, as remote worked it out: Server is this
// attempt's; Check is CheckID, Server must answer with ID, or CheckNone, for
// a machine that gives no id; Routes are the servers to try; Asked is
// AskedByName or AskedByID, which says what reading the machine again may find.
type Dest struct{ Name, Server string; Program []string; ID string; Check Check; Routes []string; Asked Asked }
func DestNamed(config.Host) Dest  // an entry as it is: CheckNone
type Peer interface {
    Call(ctx, to Dest, from Origin, argv []string) (Reply, error)
}
// Implemented by backend/rex and the fake.
type Hosts interface {
    Listed(ctx) ([]ListedHost, error)                       // rex hosts list: each label and its endpoints
    Identify(ctx, server string) (backend.ServerID, error)  // server status; "" is this machine's own
}
type Routes interface {                                     // machines.json; a cache
    Load(ctx) ([]CachedMachine, error)
    Save(ctx, []CachedMachine) error
}
// Directory: which machine a name or an id means. The pure rules are in
// machine.go: SameServer, AnswersAs (does a server answer as a Dest), InFront,
// group, shownName, routeOrder; Machine.Dest, which fails with ErrThisMachine
// or ErrNoRoute.
// cache.go: CachedMachine's State (KeptOne, KeptShared) and rebuild.
type Directory struct{ Config; Hosts; Routes }
func (Directory) Entries(ctx) ([]Entry, error)
func (Directory) Machine(ctx, nameOrID string) (Machine, found bool, err error)
func (Directory) Target(ctx, q string) (core.Target, Machine, error)  // what -w names
func (Directory) Host(ctx, h string) (Machine, error)                 // what --host names: ErrReservedHost, ErrUnknownHost
type Listed      // every entry there is: ListedAs(entries), or ListUnknown() when rex's host list could not be read
func (Directory) Meet(ctx, asked []Entry, listed Listed) []Meeting    // ask the entries, learn
func (Directory) Learn(ctx, self backend.ServerID, []Seen, listed Listed) []Meeting // a read of some or every entry
func (Directory) Forget(ctx, id string); func (Directory) MarkRoute(ctx, id, route string, down bool) // the cache
func (Directory) Whereabouts(ctx, id string) (Whereabouts, error)      // where the machine with this host id is: Found (with the Machine), Shared, Unheard or Absent; the pure locate classifies
func (Directory) Names(ctx, ids []string) map[string]string            // this machine's name now for each id it can name
func (Directory) HostNamed(ctx, name string) (Dest, bool, error) // Machine's answer as a Dest
func (Directory) OwnID(ctx) (string, error)                             // this machine's host_id, read live
func (Directory) Clashes(ctx) []string                                  // labels spelled as host.name or a [hosts] key that reach another server
// Who is let in (section 4): Sender gathers what this machine knows of the
// claimed id and name; the pure admit(claim, idAnswer, nameAnswer) holds the table.
type Claim struct{ Name, ID string }
func (Directory) Sender(ctx, Claim) (Machine, error) // ErrOwnHost, ErrUnknownHost (+ ErrIDOurs, ErrIDShared or ErrIDUnread), ErrSenderHere, *OtherSenderError
type SentBy struct{ Host, Claimed, ID string }
func SameSender(a, b SentBy) bool // by id when both have one, else when a name of one is a name of the other
type SenderID struct{ Next Peer; Hosts Hosts }  // Peer: adds this machine's own id (Hosts.Identify; no call while it cannot be read), resends once without it to an older receive when there is a host.name
var ErrNoIdentity error                       // no host id and no host.name: no call is made
type NeedsNameError struct{ Host string }     // an older receive, and no host.name to resend with
func TryLater(Reply) bool                     // receive's refusal of an unheard host id: "no listed machine has answered here with its host id"
type Reach struct{ Directory }
func (Reach) Try(ctx, to Dest, try func(Dest) error) error // the routes in order, and what a route that answers as another machine means: one place for every command
type Router struct{ Next Peer; Directory }   // Peer: Call is Reach.Try around Next.Call; wire puts SenderID inside it
// A Routes that cannot be read or written is an empty cache, reported once
// through Directory.Warn; no command fails for it.
var ErrOtherMachine error  // a route answered as another machine: nothing ran
type ChangedError struct{ Name string } // "NAME is now a different machine"
// QueuedBy, for a queue entry with no by_host_id, looks the name after its @
// up with HostNamed; with Whereabouts, OwnID and Names it is deliver.Machines.
func (Directory) QueuedBy(ctx, by string) (core.Target, Dest, error)
var ErrNoProgram, ErrUnknownOutcome error
var ErrUnreachable error // no run was asked for (ls, new or rex itself failed): nothing ran
type NoReplyError struct{ Host string; Status int; Stderr string }
// Client: the rules for calling another machine over Peer.
type Client struct{ Peer; Clock clock.Clock; Timeout, WaitSlice time.Duration }
func (Client) Call(ctx, to, from, argv, extra time.Duration) (Reply, error) // bounded by Timeout + extra
func (Client) Wait(ctx, to, from, timeoutMS int64, argv func(ms int64) []string) (Reply, error)
func (Client) QueueAndWait(ctx, to, from, pane, text, timeoutMS, waitArgv, queued func(Queued)) (Queued, Reply, error)
type CallError struct{ Kind CallKind; Host string; Waiting bool; Err error } // Unknown, NoProgram, NoReply, Other
type ErrTooOld struct{ Host, What string }
const ExitFailed, ExitTimeout, ExitUnknown = 1, 2, 4 // exit statuses a reply carries

// store
type HeldMail struct {
    ID            string        // the message id, made once by the sender
    For           HeldFor       // the file it is held in: ForName(host) or ForID(host_id)
    Host, Target  string        // destination machine; PANE as addressed
    From          remote.Origin // without MessageID
    Subject, Body string
    HeldAt, LastTry time.Time
    Attempts      int
    Unknown       bool          // some attempt's outcome was unknown
    LastError     string
    Stall         bool          // stall mail: nobody is told if it is given up
    GaveUp        string        // given up, its notice not yet sent: the audit action
}
type HeldFor struct{ /* comparable */ }   // ForName, ForID; Name(), ID() (string, bool); String()
type Outbox interface {
    Hold(ctx, m HeldMail) error               // refuses past limits.outbox_messages
    Held(ctx) (map[HeldFor][]HeldMail, error) // per file, oldest first
    Update(ctx, m HeldMail) error
    Remove(ctx, f HeldFor, id string) error
}
```

- `internal/remote` holds `Peer`, a fake for tests, the reply line's
  encoding and decoding, and `Client`, which owns each call's bound, the
  wait's slices and how a lost reply or an older rex-agents is told apart.
  The Rex implementation lives in `internal/backend/rex`, so the rule that
  nothing outside that package knows the `rex` CLI still holds.
- `cli` → `remote`, `core`. Each command parses its target first; a remote one
  goes through `remote.Client`, mail through the outbox, and a start-agent
  that lends the SSH agent through `app.LendingStart`. None resolves its pane
  on this machine.
- `deliver` sends stall mail to a remote `by` through the outbox. It finds
  machines through `deliver.Machines`, an interface it declares and
  `remote.Directory` implements: `QueuedBy` (by name, through `Machine`),
  `Whereabouts` (by `by_host_id`), `OwnID` and `Names` (the wake line's names);
  tests use a fake, and it is always set. `hook` takes the same `Names`.
  `Outbox.Send` takes the host the caller found and calls it as it is; a held
  message's machine is found again through `outbox.Machines` (`HostNamed`
  for mail held by name, `Whereabouts` for mail held by id), which
  `remote.Directory` implements.
- `core.MailSummary` items and `store` carry the sender's host and `host_id`
  beside its label, so the wake line can say `label@host`. A queue entry
  carries `by_host_id` beside `by`.
- A message gains an optional `origin_id`, set only for mail from another
  machine. `MailStore.Send` returns the stored message's id when the mailbox
  already holds that `origin_id` from the same machine
  (`remote.SameSender`), which also compares `store.Sender.Claimed`, the name
  the sender claimed, stored as the optional `from.claimed`.
- `store/file` and `store/memory` implement `Outbox`. `cli` and `deliver`
  hold mail through `internal/outbox`, which also runs a machine's retry
  round. `watcher` gains an outbox loop beside its prune loop, independent of
  the Rex event connection; its seam is `Held` and `Round(HeldFor)`, which
  returns `outbox.RoundResult` (the messages left, and `Answered`,
  `Unanswered` or `Waited`).
- `app` holds the caller's identity, `app.Caller`: the sender of a received
  command (`app.Received`: the origin under this machine's name for it, and
  the name it claimed), or the pane a command runs in. `app.Receiver` admits
  a sender and holds the commands another machine may run; `app.Mailer` and
  `app.Queuer` send mail and queue for the caller. `agent` and the `Backend`
  interface do not change.

## 6. Config

Built-in defaults, added to `config show --defaults`:

```toml
[host]
  name = ""                      # this machine's name for itself; needed only by machines on 0.6.0 or older

[remote]
  program = ["rex-agents"]       # the command on the other machine; its login shell's PATH applies
  session = "rex-agents"         # session there that holds the throwaway blocks
  timeout = "20s"
  wait_slice = "1m"              # longest one call of a wait; a silent HOST ends it in this plus timeout
  list_timeout = "2s"            # longest list-agents --all-hosts waits for one machine

[limits]
  remote_reply_bytes = 1048576
  outbox_keep = "72h"            # a held mail older than this is dropped
  outbox_messages = 100          # held mail across all machines

[timing]
  outbox_retry = "30s"           # first delay between a machine's rounds
  outbox_retry_max = "5m"        # the delay doubles up to this
```

Config load refuses `timing.outbox_retry_max` below `timing.outbox_retry`.

User config, per machine: nothing when the other machines are in its Rex
host list, under any label. A `host.name` only while another machine runs
0.6.0 or older, equal to that machine's label for this one.

```sh
rex hosts add laptop laptop-rex.example.ts.net   # any label
```

`[hosts]` is optional: an override for a machine that needs an `ssh://` server
or its own program.

```toml
[hosts.laptop]
  server  = "ssh://me@laptop"                # anything `rex -S` accepts; required
  program = ["/opt/rex-agents/bin/rex-agents"]  # optional; replaces remote.program for this host
```

`[hosts.*]` is read from the config file only; it has no environment override.

## 7. Trust

Whoever can reach a machine's Rex server can already run commands and type
into panes there, so `receive` grants nothing new. The sender's host, id, pane
and label are a claim the receiver cannot check. The id is no secret: anyone
who can reach that Rex server can read it. What it improves is the reply,
which goes to a route this machine read the id from itself; a listed machine
gains only that its label no longer has to match its `host.name`, and a
machine with no `host.name` is let in by its id, as any listed machine is. Mail from another machine is
printed inside the same "untrusted content" fence as local mail, and the wake
line still carries no subject or body. The reply line is parsed as JSON and its
text printed as data; nothing in it is run.

## 8. Build steps

Each step is one PR and ends on its check. Step 1 lands first and alone. Steps
2 to 5 then run side by side: they meet only at the `Peer` interface, the reply
line and the config that step 1 fixes. Step 6 is last.

Each step edits the lines of `DESIGN.md` it makes untrue, named in the step.

1. **Foundation.** Config: `host.name`, `[hosts.*]`, `[remote]`,
   `limits.remote_reply_bytes`, host names refused at load. `core.ParseTarget`
   and `core.SenderName`. `internal/remote`: `Peer`, `Origin`, `Reply`, the
   errors, a fake, and the reply line's encoding and decoding. A `Peer` in
   `internal/backend/rex` whose `Call` returns "not built", wired into the
   CLI's dependencies and into `deliver`. `DESIGN.md`: the opening line, the
   `PaneRef` comment and the defaults block in section 7. Check: table tests
   for the split rule (a label with `@`, an unknown host, the machine's own
   name), for a refused host name, for `SenderName` leaving a local sender
   unchanged, and for a reply line round trip including a cut one;
   `config show --defaults` matches `DESIGN.md`.
2. **`receive`.** The command, the allowed list, the origin for mail and
   queue, the message id, the reply line for every outcome; the sender's host
   in `MailSummary`, printed mail, the wake line and `queue ls`. `DESIGN.md`:
   the `receive` row in section 6 and the wake-line text. Check: CLI tests
   against the fake backend and memory stores for each allowed and refused
   command, an unknown `--from-host`, a machine with no `host.name`, a cut
   reply, and the same message id sent twice stored once.
3. **`Peer` over Rex.** In `internal/backend/rex` only: the three `rex -S`
   calls, the outcome table, the session rule, the deadline, the block closed
   on every exit path. Check: recorded-runner tests for each row of the
   outcome table, two sessions with the label, a deadline, and a block closed
   on interrupt.
4. **Routing.** Every command in section 4 parses its target and hands a
   remote one to `Peer`: `PANE@HOST`, `--host`, the origin, a fresh message
   id for each mail, the deadline per command, printing the reply, the
   `read-agent-messages` refusal. `DESIGN.md`:
   the command table in section 6 and the "Not built" list. Check: CLI tests
   with the fake `Peer` that each command hands over the right command line,
   origin and deadline, prints the reply and exits with its status, and maps
   each `Peer` error to its row of the outcome table.
5. **Stall mail.** `deliver` mails a remote `by` through `Peer`, with the
   remote text. `DESIGN.md`: the stall-mail rule in section 4. Check: `deliver`
   tests with the fake `Peer` for one mail per stall, the remote text, and a
   `Peer` that fails.
6. **Live test.** `tests/live/remote.sh HOST`, gated by `REX_AGENTS_LIVE=1`:
   the section 9 loop of `DESIGN.md` with the orchestrator here and the worker
   started on HOST, a permission prompt answered from here and the pane closed
   from here. HOST is prepared first by `tests/live/remote-setup.sh`, run on
   HOST, which builds rex-agents into an e2e root there and writes a wrapper
   that sets the throwaway state dir and config; the local throwaway config
   names that wrapper as `hosts.HOST.program`. Check: it passes over the
   tailnet in both directions between the Mac and the Linux host, and over
   `ssh://` once a route exists.
7. **Held mail.** The outcome rows of section 4 as corrected, the outbox
   store, holding on send and for stall mail, the watcher's retry loop, the
   give-up notice, the audit actions and `outbox ls`. `DESIGN.md`: the
   storage list, the defaults block, the `send-agent-message` row and an
   `outbox ls` row. Check: CLI, store, watcher and `deliver` tests with the
   fake `Peer` and clock; `tests/live/remote-outbox.sh HOST`, with HOST made
   unreachable partway by a person and then brought back, delivers one mail
   once, and measures M1, M2 and M3. Taking HOST off the network is the case
   the outbox is for; stopping its Rex server does not last where a service
   keeps the server running. The mail goes to a plain pane on HOST, not to an
   agent: an agent on HOST could not send while HOST is unreachable.

## 9. Out of scope

- Reading another machine's mailbox.
- Retrying or holding any command but mail for an unreachable machine.
- A hub store shared by several machines.
- Discovering machines from the tailnet, or adding them to `rex hosts`:
  rex-agents only reads that list.
- Verifying a sender's identity.
