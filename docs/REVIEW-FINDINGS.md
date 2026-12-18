# Review findings

Open findings in `cmd/` and `internal/`, each confirmed by reading the code at
v0.9.0. None has been reproduced with a failing test: write one before fixing
it, and delete the item from this file in the PR that settles it.

## Code and DESIGN.md disagree

- **File modes.** Section 5 says directories `0700` and files `0600`.
  `internal/lock/lock.go:35,38,58,61` uses `0755` and `0644`, and
  `internal/app/watcher.go:297` creates the state dir `0755` when
  `service install` is the first command run.

## Findings

1. **The draft guard types when no prompt line is found.**
   `internal/app/inspect.go:137-138` returns a draft only for
   `ok && typed != ""`, so a rest-state screen with no line matching
   `screen.prompt_line` reads as "no draft", is typed into, and Enter is
   pressed. The guard is meant to fail safe. Fix: for an adapter with
   `prompt_line` set, treat `!ok` as held.
2. **A held draft costs about 24 `rex` processes per second per pane with an
   adapter.** `internal/watcher/watcher.go:454-455` re-arms at `timing.poll`
   (250 ms), and each pass runs `Status` three times
   (`internal/app/dialogs.go:139`, `internal/deliver/deliver.go:137`,
   `internal/app/inspect.go:28`) plus `Foreground`, `size` and `capture`.
   Trigger: text left in the input box while mail or a queue entry waits. Fix:
   back off the held poll and reuse the record in the hints.
3. **One unreadable `pane.json` or `queue.json` stops queue delivery for every
   pane.** `internal/store/file/queue.go:155-179`: `all()` returns the error,
   and `Claim`, `Update` and `Remove` all go through it. Trigger: a pane
   directory written by a newer version, or a corrupt file. Fix: skip and
   report that pane.
4. **Prune can delete a write that reported success.**
   `internal/store/file/prune.go:94` runs `RemoveAll` while holding a lock on a
   file inside the directory being removed. A writer that creates a fresh
   `.lock` during the removal passes the same-file check
   (`internal/store/file/file.go:191`) and its save is deleted. Needs a write
   to a pane quiet for `limits.mail_keep_closed` at the moment prune runs. Fix:
   rename the directory aside under the lock, then remove it.
5. **Status text and labels are printed raw.** `internal/cli/peek.go:92` prints
   the record's kind and message, which a program in a pane sets through
   OSC 7501, and `internal/cli/list.go:92` prints pane labels. `queue ls` and
   mail go through `oneLine`. `ParseVT` (`internal/backend/rex/vt.go:89`) also
   lets C1 controls (U+0080 to U+009F) through to `capture-pane`.
6. **A `rex` call that times out is reported as "exit -1".**
   `internal/backend/rex/runner.go:67-70` wraps the killed process as an
   `ExitError` and loses the deadline as the cause. No `cmd.WaitDelay` is set,
   so a child holding stdout would keep `Run` past the timeout.

## Suggestions

- Resync panes with pending work on a timer. The watcher resyncs only when it
  connects to `rex events` (`internal/watcher/watcher.go:125`), so it has no
  backstop for a missed or stalled stream, unlike the store's rescan.
- Rotate `audit.jsonl` (`internal/store/file/audit.go:52` only appends) and
  trim read messages from open mailboxes. Both grow without bound, and
  `mail.json` is rewritten and fsynced whole on every send.
- Refuse control characters other than newline and tab in `queue` TEXT.
  `core.ValidateAdd` checks only emptiness and size, and the text goes into the
  pane as given.
- Read `mail.json` once in `Mail.Summary`
  (`internal/store/file/mail.go:162-175` reads it twice, not atomically).
