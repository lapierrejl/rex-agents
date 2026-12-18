# Differential check

`diffcheck.sh BASE HEAD` builds `rex-agents` from two git refs and runs the
same cases against each build. Then it diffs, case by case:

- what each build printed on stdout and stderr;
- its exit status;
- the state it left in its state dir;
- every call it made to `rex`, `systemctl` or `launchctl`.

A refactor that should change nothing should pass it.

```sh
tests/diff/diffcheck.sh main HEAD
```

| Exit | Meaning |
|---|---|
| 0 | The two builds behaved the same; the last line counts the cases. |
| 1 | They differ; the output is the `diff -r` of the two runs. |
| 2 | Setup failed: a bad ref, a failed build, or a missing tool. |

It needs `git`, `go`, `tar`, `jq` and `diff` on `PATH`. The stub `rex`
ignores `PATH`, so it also needs `jq` in `/usr/bin`, `/bin`, `/usr/local/bin`
or `/opt/homebrew/bin`. It has been run on Linux only, not on macOS.

## What it builds

It builds the two commits, not the working tree. Edits not yet committed are
not part of either build, and the script warns when there are some outside
`tests/diff/` and one of the refs is `HEAD`. The cases, stubs and fixtures
come from the checkout the script runs from, for both builds. So a change to
`tests/diff/` takes effect at once, and when a PR changes `tests/diff/`
alongside Go code, both builds run its new cases. A reviewer of such a PR
should check that no case was dropped or weakened.

## What it never touches

- **Your checkout.** Each ref is built from `git archive` into a temp dir.
  No worktree is made and no file in the checkout changes.
- **Your Rex, config, state and service.**
  - Every case runs under `env -i`.
  - `HOME` and the XDG directories are in a fresh temp dir.
  - The config is a temp file named by `REX_AGENTS_CONFIG`; it sets
    `rex.binary` to `stub/rex`.
  - `PATH` holds only `stub/`.

The temp dir is removed on exit.

The build itself runs in your normal Go environment: it uses your `GOCACHE`,
`GOMODCACHE` and `GOFLAGS`, and may download modules or a toolchain that a
ref needs.

## The stubs

- `stub/rex` logs its argv and answers from recorded output: the fixtures in
  `internal/backend/rex/testdata`, plus `internal/agent/testdata`'s Claude
  permission prompt. Any call it does not know exits 1 with
  `stub rex: unhandled: <argv>`, so a new call shows up in the diff.
  - **Panes:** the three panes of `window_ls.json`: one on a trust dialog,
    one idle, one on a permission prompt. Also the pane `start-agent`
    creates, which comes up ready.
  - **Other machines, by server:** `box-server` has a rex-agents session;
    `fresh-server` has none, so one is made; `down-server` cannot be reached.
  - **`forward ssh-agent`** on any server logs its call and exits 0 at once,
    and `forward ls` lists no forwards. `box-server` also lists the panes of
    `window_ls.json`, for `forward-ssh-agent -w`.
  - **Replies from another machine:** a case can choose the reply
    (`run -r`). Without one, a queue gets an entry id and anything else exits
    0 with the forwarded argv as its output.
  - **Screens:** a case can choose the screens captures return, in order
    (`run -v`), so a pane can change between two reads.
- `stub/systemctl` and `stub/launchctl` log their argv and exit 4. So
  `service install` stops at its first `systemctl` call.

## The cases

The case list is `cases()` in `diffcheck.sh`, and `run`'s options are
described above it.

- Each case starts from a fresh state dir unless it continues the case
  before it (`-k`).
- The `cross-*` cases have one build write state and the other read it.
- `--help` is walked from each command's "Available Commands". The hidden
  `__complete` command is not used: it lists flags among the subcommands,
  and for some commands it prints a `[Debug] [Error]` line as a candidate.

## What it does not compare

- **Times.** Every RFC 3339 time is reduced to its shape before the diff,
  since times differ between runs. So a time written in another zone, or
  shifted, passes. On a machine whose zone is UTC, even a change from local
  time to UTC passes. Ages such as `0s ago` are replaced in the cases marked
  `-a`.
- **Message ids.** Random 32-hex-digit ids are replaced, in output, state
  and file names.
- **How often a wait polls.** A case marked `-s` keeps each distinct call
  once, with `1` or `many` for how often it was made. So a wait that polls
  at a different rate passes.
- **The order of calls made at once.** A case marked `-o` records its calls
  sorted, since calls to several machines at once arrive in any order.
- **Hung cases.** A case that runs longer than 60 s is killed and recorded
  as killed.

Not covered: `watch`, which runs until stopped, and the delivery it does.
`start-agent` is covered only as far as a pane that is ready at once.
