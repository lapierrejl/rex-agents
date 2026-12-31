# Review findings

Open findings in `cmd/` and `internal/`, each confirmed by reading the code at
v0.9.0. None has been reproduced with a failing test: write one before fixing
it, and delete the item from this file in the PR that settles it.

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
