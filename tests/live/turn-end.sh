#!/usr/bin/env bash
# A worker ends its turn while background work runs, so Rex keeps reporting it
# working. The mail wake must still be typed, because the harness's turn hook
# says the turn ended. Usage: turn-end.sh claude|omp
#
# The worker gets its turn hooks for this run from a claude --settings file or an
# omp -e extension. Both layer over the person's own config, which stays as it
# is, so the person's own hooks run as well. omp needs
# REX_AGENTS_E2E_OMP_EXTENSION, the extension file that ships. Exit status: 0
# pass, 1 fail, 2 usage.
set -euo pipefail
[[ ${REX_AGENTS_LIVE:-} == 1 ]] || {
  echo "$(basename "$0") starts real agents and a real Rex session, and spends their tokens. Set REX_AGENTS_LIVE=1 to run it." >&2
  exit 2
}
harness=${1:?usage: turn-end.sh claude|omp}
here=$(cd "$(dirname "$0")" && pwd)
root=${REX_AGENTS_E2E_ROOT:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents-e2e}
run_id="e2e-turnend-$harness-$(date +%s)"
run_dir="$root/$run_id"
mkdir -p "$run_dir"
sleep_s=${REX_AGENTS_E2E_BG_SECONDS:-150}
wake_within=$((sleep_s - 40))

# shellcheck source=/dev/null
source "$here/setup.sh"
invocations=$REX_AGENTS_E2E_INVOCATIONS
audit="$REX_AGENTS_PATHS_STATE_DIR/audit.jsonl"

session=

# shellcheck disable=SC2154
cleanup() {
  [[ -n $session ]] && rex kill "$session" >/dev/null 2>&1 || true
  kill "$watcher" 2>/dev/null || true
}
trap cleanup EXIT
fail() {
  echo "FAIL [$harness turn-end]: $*" >&2
  cp -- "$run_dir/watch.log" "$run_dir/../$run_id.watch.log" 2>/dev/null || true
  [[ -z ${worker:-} ]] || rex-agents capture-pane -w "$worker" --lines 60 >&2 2>&1 || true
  exit 1
}

case $harness in
  claude)
    cmd() { printf "sh -c '[ -z \"\$REX_BLOCK\" ] || rex-agents hook claude %s || true'" "$1"; }
    jq -n --arg ups "$(cmd UserPromptSubmit)" --arg pre "$(cmd PreToolUse)" --arg post "$(cmd PostToolUse)" --arg stop "$(cmd Stop)" '
      def h($c): [{hooks: [{type: "command", command: $c, timeout: 5}]}];
      {hooks: {UserPromptSubmit: h($ups), PreToolUse: h($pre), PostToolUse: h($post), Stop: h($stop)}}' >"$run_dir/settings.json"
    start_args=(--settings "$run_dir/settings.json" --allowedTools 'Bash')
    bg_prompt="Use the Bash tool with run_in_background true to run: sleep $sleep_s. Then reply with the single word ok and end your turn."
    ;;
  omp)
    [[ -f ${REX_AGENTS_E2E_OMP_EXTENSION:-} ]] || {
      echo "set REX_AGENTS_E2E_OMP_EXTENSION to the omp extension that ships (rex-agents-omp-agent-state.ts)" >&2
      exit 2
    }
    start_args=(-e "$REX_AGENTS_E2E_OMP_EXTENSION")
    bg_prompt="Start this command in the background without waiting for it, using your bash tool with async: true: sleep $sleep_s. Then reply with the single word ok and end your turn."
    ;;
  *) echo "usage: turn-end.sh claude|omp" >&2; exit 2 ;;
esac

echo "== worker with its turn hooks, a background command, an idle sender"
session=$(rex new "$run_id" -c "$root" --json | jq -er .session_id)
repo="$root/repo"
if [[ ! -d $repo/.git ]]; then
  git init -q "$repo"
  git -C "$repo" commit -q --allow-empty -m init
fi
sender=$(rex window new sender -s "$session" -c "$root" --focus=false --json -- "$here/fake-orchestrator" "$run_dir/sender.log" | jq -er '.block_ids[0]')
started=$(rex-agents start-agent "$harness" --session "$session" --name "$run_id" --cwd "$repo" --json -- "${start_args[@]}" || true)
case $(jq -r .outcome <<<"$started") in
  ready) ;;
  *) fail "start-agent: $(jq -c . <<<"$started")" ;;
esac
worker=$(jq -er .pane <<<"$started")
rex-agents queue -w "$worker" "$bg_prompt"

echo "== the worker reports working while its turn is over"
deadline=$((SECONDS + 120))
until grep -qF "hook $harness $([[ $harness == omp ]] && echo agent_end || echo Stop)" "$invocations"; do
  ((SECONDS < deadline)) || fail "the turn-end hook never ran"
  sleep 2
done
state=$(rex-agents list-agents --json | jq -r --arg w "$worker" '[.agents[] | select(.pane == $w)][0].state // "unknown"')
[[ $state == working ]] || fail "expected Rex to report working while the background command runs, got $state"

echo "== mail to the worker: the wake line is typed within $wake_within s"
REX_BLOCK="$sender" rex-agents send-agent-message -w "$worker" --subject "$run_id" 'turn-end e2e'
deadline=$((SECONDS + wake_within))
until [[ -f $audit ]] && jq -e --arg p "$worker" 'select(.action == "wake" and .pane.pane == $p and .verdict == "submitted" and (.state_before | IN("idle", "done")))' "$audit" >/dev/null 2>&1; do
  ((SECONDS < deadline)) || fail "no wake typed into the worker while its background command ran"
  sleep 2
done
if jq -e 'select(.action | IN("type", "wake")) | select(.state_before | IN("blocked", "error", "unknown"))' "$audit" >/dev/null 2>&1; then
  fail "audit.jsonl records typing into a blocked, error or unknown pane"
fi
grep -qF "$worker"$'\t' "$invocations" || fail "the worker never ran this run's build of rex-agents"

rex-agents close-window -w "$worker" || true
rm -rf "$run_dir"
echo "PASS [$harness turn-end]"
