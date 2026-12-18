# shellcheck shell=bash disable=SC2154,SC2034
# Sourced by loop.sh. Builds rex-agents into the e2e root, isolates it from the
# person's config, mail and queue, and runs its watcher for this run only. No
# service is installed; tests/live/service.sh covers that on its own.
#
# Needs $root, $run_id, $run_dir (this run's own directory) and $here.

repo_root=$(cd "$here/../.." && pwd)
bin="$run_dir/bin"
mkdir -p "$bin" "$run_dir/state"
mkdir -p "$bin/real"
(cd "$repo_root" && go build -o "$bin/real/rex-agents" ./cmd/rex-agents)

# A shim named rex-agents logs each run with the pane that made it, then runs
# the build. REX_AGENTS_* variables reach agent panes, so the log path does too.
export REX_AGENTS_E2E_INVOCATIONS="$run_dir/invocations.log"
: >"$REX_AGENTS_E2E_INVOCATIONS"
invocations=$REX_AGENTS_E2E_INVOCATIONS
cat >"$bin/rex-agents" <<'SHIM'
#!/usr/bin/env bash
printf '%s\t%s\n' "${REX_BLOCK:-}" "$*" >>"$REX_AGENTS_E2E_INVOCATIONS"
exec "$(dirname "$0")/real/rex-agents" "$@"
SHIM
chmod +x "$bin/rex-agents"
export PATH="$bin:$PATH"

# No agent flags from the person's own file leak into a run. Trust dialogs are
# accepted here, in panes rex-agents starts, because the run's folders are
# fresh. The default is to leave them for a person. omp has no trust dialog.
export REX_AGENTS_CONFIG="$run_dir/config.toml"
cat >"$REX_AGENTS_CONFIG" <<'TOML'
version = 1

[agents.claude.dialogs]
trust = "accept"

[agents.codex.dialogs]
trust = "accept"
TOML
export REX_AGENTS_PATHS_STATE_DIR="$run_dir/state"
# An installed watcher service is the person's: commands that start the service
# on demand must look for a label that is not installed.
export REX_AGENTS_SERVICE_LABEL="com.lapierrejl.rex-agents-e2e-$$"

rex-agents watch >"$run_dir/watch.log" 2>&1 &
watcher=$!
# A second watcher on the same state dir exits at once; the run would then
# wait on a watcher that is not ours.
sleep 1
kill -0 "$watcher" 2>/dev/null || { echo "the watcher exited: $(cat "$run_dir/watch.log")" >&2; exit 1; }
