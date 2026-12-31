# Review findings

Open findings in `cmd/` and `internal/`, each confirmed by reading the code at
v0.9.0. None has been reproduced with a failing test: write one before fixing
it, and delete the item from this file in the PR that settles it.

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
