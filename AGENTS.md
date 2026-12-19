# rex-agents

`docs/DESIGN.md` is the contract: section 2 gives the package layout and which way dependencies point, section 3 the interfaces. Read it before adding a package, an interface or a cross-package call.

## Where code goes

Each rule keeps one concern in one place, so it can be tested with fakes and changed without touching callers.

- `internal/cli` parses flags, calls `internal/app` or a store, prints, and maps errors to exit codes. A decision or a multi-step workflow belongs in `internal/app`, which imports no cobra and prints nothing, so the workflow is testable without a terminal.
- The delivery rules are pure functions in `internal/core`: standard library only, no I/O, no goroutines, no `time.Now`.
- Only `internal/backend/rex` knows the `rex` CLI exists. Callers pass and get back the `backend` package's types, never rex arguments or JSON.
- Only `internal/store/file` knows a path or a file format.
- A seam between packages is an interface declared in the package the design names for it (`backend`, `store`, `clock`, `agent`, `service`, `remote`), with its implementations beside it, in that package or its subpackages. A small seam at one package's edge, such as a runner for an external command, may be declared by the package that uses it.
- Tests use the fakes and in-memory stores (`backend/fake`, `store/memory`, the fake clock and Peer), never Rex or a real agent.

Some command files in `internal/cli` still hold decisions that belong in `internal/app`. They are not a pattern to copy: put new logic in `internal/app`.

## Checks

Before reporting a change done, run the commands in the "Tests" section of `docs/DEVELOPMENT.md` and keep the docs tests passing (they check `docs/GUIDE.md` and the design's defaults against the CLI and config).
