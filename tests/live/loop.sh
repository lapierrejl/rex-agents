#!/usr/bin/env bash
# The handing-off orchestrator loop, end to end, for one harness on the local
# Rex server. See docs/DESIGN.md section 9. Usage: loop.sh claude|omp|codex
#
# REX_AGENTS_E2E_ORCHESTRATOR=claude swaps the fake orchestrator for a real
# Claude Code pane that runs the loop itself.
#
# Exit status: 0 pass, 1 fail, 2 usage, 3 BLOCKED (a login prompt, or a trust
# prompt the config did not accept, that the person must answer), 4 SKIPPED-NO-BLOCK (the
# loop passed but the harness never reported blocked).
#
# This script presses no key in a worker pane itself: prompts go through
# rex-agents queue, and the trust dialogs setup.sh's config accepts are answered by
# rex-agents itself. A harness with DENY_LABEL gets its blocked prompt
# answered through peek-prompt and respond; any other blocked pane is closed.
set -euo pipefail
[[ ${REX_AGENTS_LIVE:-} == 1 ]] || {
  echo "$(basename "$0") starts real agents and a real Rex session, and spends their tokens. Set REX_AGENTS_LIVE=1 to run it." >&2
  exit 2
}

harness=${1:?usage: loop.sh HARNESS}
here=$(cd "$(dirname "$0")" && pwd)
settings="$here/harness/$harness.env"
[[ -f $settings ]] || { echo "no settings for harness '$harness': $settings" >&2; exit 2; }
BLOCK_OPTIONAL=0
DENY_LABEL=
RULES_FILE=
BLOCK_CLEANUP=
RULES_NAME=
# shellcheck source=/dev/null
source "$settings"
[[ -n $BLOCK_PROMPT ]] || { echo "$harness: no BLOCK_PROMPT in $settings; cannot test blocked" >&2; exit 2; }

# A harness that needs a Codex rules file says so in its env file. The check
# asks Codex itself whether the installed rules allow the rex-agents command.
if [[ -n $RULES_FILE ]]; then
  codex_home=${CODEX_HOME:-$HOME/.codex}
  shopt -s nullglob
  installed=("$codex_home"/rules/*.rules)
  shopt -u nullglob
  rule_args=()
  for f in "${installed[@]}"; do rule_args+=(--rules "$f"); done
  install_cmd=$(printf 'mkdir -p %q && cp %q %q' "$codex_home/rules" "$here/harness/$RULES_FILE" "$codex_home/rules/$RULES_NAME")
  decision=
  if ((${#rule_args[@]} > 0)); then
    # A failing check (codex missing, a rules file that does not parse) is not
    # a "not allowed" decision: say so and keep codex's own message.
    check=$(codex execpolicy check "${rule_args[@]}" rex-agents send-agent-message) || {
      echo "$harness: codex execpolicy check failed (see its message above); fix the installed rules in $codex_home/rules" >&2
      exit 2
    }
    decision=$(jq -r '.decision // empty' <<<"$check")
  fi
  if [[ $decision != allow ]]; then
    echo "BLOCKED [$harness]: Codex has no rule allowing the rex-agents command. Install it once:" >&2
    echo "  $install_cmd" >&2
    exit 3
  fi
fi

mode=${REX_AGENTS_E2E_ORCHESTRATOR:-fake}
case $mode in
  fake) ;;
  claude)
    [[ $harness == claude ]] || { echo "real orchestrator mode runs with a claude worker" >&2; exit 2; }
    # shellcheck source=/dev/null
    source "$here/harness/orchestrator.env"
    ;;
  *) echo "REX_AGENTS_E2E_ORCHESTRATOR must be unset or claude, got '$mode'" >&2; exit 2 ;;
esac

root=${REX_AGENTS_E2E_ROOT:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents-e2e}
timeout_ms=${REX_AGENTS_E2E_TIMEOUT_MS:-300000}
run_id="e2e-$harness-$(date +%s)"
run_dir="$root/$run_id"
log="$run_dir/typed.log"
mkdir -p "$run_dir"
: >"$log"

# keep_evidence writes what a failed run leaves behind into $run_dir/fail,
# before anything is closed: the panes, the queue, the audit log, the unread
# mail and the watcher's log. Each command's failure is recorded, not fatal.
keep_evidence() {
  local d="$run_dir/fail" p name
  mkdir -p "$d"
  for p in worker orch; do
    name=${!p:-}
    [[ -n $name ]] || continue
    { rex-agents capture-pane -w "$name" --lines 200 2>&1 || echo "capture-pane exit $?"; } >"$d/$p-pane.txt"
    { rex-agents queue ls -w "$name" 2>&1 || echo "queue ls exit $?"; } >"$d/$p-queue.txt"
  done
  { rex-agents read-agent-messages -w "${orch:-}" --unread --json 2>&1 || echo "read-agent-messages exit $?"; } >"$d/orch-unread.json"
  cp -- "${audit:-/dev/null}" "$d/audit.jsonl" 2>/dev/null || true
  cp -- "$run_dir/watch.log" "$d/watch.log" 2>/dev/null || true
  echo "evidence kept in $d" >&2
}

fail() {
  echo "FAIL [$harness]: $*" >&2
  keep_evidence
  for f in worker-pane.txt orch-pane.txt; do
    [[ -f $run_dir/fail/$f ]] && { echo "-- $f"; tail -30 "$run_dir/fail/$f"; } >&2
  done
  exit 1
}
blocked() { echo "BLOCKED [$harness]: $* " >&2; exit 3; }
step() { echo "== $*"; }

watcher=
repo=
cleanup() {
  [[ -n ${session:-} ]] && rex kill "$session" >/dev/null 2>&1 || true
  [[ -n $watcher ]] && kill "$watcher" 2>/dev/null || true
  [[ -n $BLOCK_CLEANUP ]] && rm -f -- "${BLOCK_CLEANUP/#\~/$HOME}" 2>/dev/null || true
  if [[ -n ${wt_path:-} ]]; then
    git -C "$repo" worktree remove "$wt_path" >/dev/null 2>&1 && git -C "$repo" branch -d "$run_id" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

# shellcheck source=/dev/null
source "$here/setup.sh"
invocations=$REX_AGENTS_E2E_INVOCATIONS

shq() { printf "'%s'" "${1//\'/\'\\\'\'}"; }

# start_blocked_check explains a start-agent outcome that needs the person.
started_ok() { # $1 = JSON from start-agent, $2 = what was started
  case $(jq -r .outcome <<<"$1") in
    ready) ;;
    trust_prompt) blocked "$2 shows a trust prompt that was not accepted (dialogs.trust in setup.sh's config); answer it in the pane, then rerun" ;;
    not_logged_in) blocked "$2 is not logged in: log $harness in, then rerun" ;;
    *) fail "start-agent $2: $(jq -c . <<<"$1")" ;;
  esac
}

step "throwaway session, orchestrator, worktree ($mode orchestrator)"
session=$(rex new "$run_id" -c "$root" --json | jq -er .session_id)

repo="$root/repo"
if [[ ! -d $repo/.git ]]; then
  git init -q "$repo"
  git -C "$repo" commit -q --allow-empty -m init
fi
git -C "$repo" worktree add -q -b "$run_id" "$repo.$run_id"
wt_path="$repo.$run_id"

if [[ $mode == fake ]]; then
  orch=$(rex window new orchestrator -s "$session" -c "$root" --focus=false --json \
    -- "$here/fake-orchestrator" "$log" | jq -er '.block_ids[0]')
else
  started=$(rex-agents start-agent "$ORCH_HARNESS" --session "$session" --name "$run_id-orch" --cwd "$root" --json -- ${ORCH_START_ARGS[@]+"${ORCH_START_ARGS[@]}"} || true)
  started_ok "$started" "the orchestrator"
  orch=$(jq -er .pane <<<"$started")
fi

# Everything below runs as the orchestrator pane in fake mode; in real mode it
# only reads.
export REX_BLOCK="$orch"

worker_name="$run_id"
[[ $mode == claude ]] && worker_name="$run_id-w"

plan_text="This is an automated test. Load no skill and run nothing else. Run exactly: rex-agents send-agent-message -w $orch --subject '$run_id PLAN' 'PLAN: e2e'  Then stop and wait."
go_text="Plan approved, go ahead. Load no skill and run nothing else. Run exactly: rex-agents send-agent-message -w $orch --subject '$run_id DONE' 'DONE: e2e'"

deadline_after() { echo $((SECONDS + timeout_ms / 1000)); }

expect_mail() { # $1 = prefix the body must start with
  local deadline got
  deadline=$(deadline_after)
  while ((SECONDS < deadline)); do
    got=$(rex-agents read-agent-messages -w "$orch" --unread --json)
    if jq -e --arg p "$1" 'any(.messages[]; .body | startswith($p))' <<<"$got" >/dev/null; then
      return 0
    fi
    sleep 2
  done
  fail "no '$1' mail from the worker within ${timeout_ms}ms"
}

audit="$REX_AGENTS_PATHS_STATE_DIR/audit.jsonl"

need_audit() { [[ -f $audit ]] || fail "no audit.jsonl at $audit: the watcher typed nothing"; }

# ran_this_build fails unless the shim in setup.sh saw the pane run rex-agents:
# a pane takes its PATH from the Rex server, so an installed rex-agents could
# have answered instead of the one built for this run.
ran_this_build() { # $1 = pane id, $2 = what it is
  grep -q -F "$1"$'\t' "$invocations" || fail "$2 never ran this run's build of rex-agents (see $invocations)"
}

check_audit_blocked() {
  need_audit
  if jq -e 'select(.action | IN("type", "wake")) | select(.state_before | IN("blocked", "error", "unknown"))' "$audit" >/dev/null 2>&1; then
    fail "audit.jsonl records typing into a blocked, error or unknown pane"
  fi
}

if [[ $mode == fake ]]; then
  step "start-agent $harness"
  started=$(rex-agents start-agent "$harness" --name "$worker_name" --cwd "$wt_path" --json -- ${START_ARGS[@]+"${START_ARGS[@]}"} || true)
  started_ok "$started" "the worker in $wt_path"
  worker=$(jq -r .pane <<<"$started")

  step "queue the brief; expect PLAN mail and a wake line"
  rex-agents queue -w "$worker" "$plan_text"
  # The wake is typed only while the mail is unread, so wait for it before reading.
  deadline=$(deadline_after)
  until grep -q 'unread message' "$log"; do
    ((SECONDS < deadline)) || fail "orchestrator was not woken"
    sleep 2
  done
  grep -q 'PLAN: e2e' "$log" && fail "wake line carried the message body"
  expect_mail 'PLAN:'

  step "go ahead; expect DONE mail"
  rex-agents queue -w "$worker" "$go_text"
  expect_mail 'DONE:'
  ran_this_build "$worker" "the worker"

  step "background wait catches blocked"
  rex-agents wait-for agent-state -w "$worker" --until blocked --timeout "$timeout_ms" --json >"$run_dir/wait.json" &
  waiter=$!
  rex-agents queue -w "$worker" "$BLOCK_PROMPT"
  if ! wait "$waiter"; then
    state=$(rex-agents list-agents --json | jq -r --arg w "$worker" '[.agents[] | select(.pane == $w)][0].state // "unknown"')
    if [[ $BLOCK_OPTIONAL == 1 && $state != blocked ]]; then
      check_audit_blocked
      rex-agents close-window -w "$worker" || true
      echo "SKIPPED-NO-BLOCK [$harness]: never reported blocked (state $state)"
      exit 4
    fi
    fail "wait-for did not see the worker go blocked"
  fi
  check_audit_blocked
  if [[ -n $DENY_LABEL ]]; then
    step "peek-prompt shows the options; respond denies; the pane leaves blocked"
    prompt=$(rex-agents peek-prompt -w "$worker" --json)
    id=$(jq -er '.prompt.id' <<<"$prompt") || fail "peek-prompt found no options: $prompt"
    n=$(jq -er --arg re "$DENY_LABEL" '[.prompt.options[] | select(.label | test($re))][0].n' <<<"$prompt") || fail "no option matches $DENY_LABEL: $prompt"
    rex-agents respond -w "$worker" "$n" --prompt "$id" || fail "respond refused"
    deadline=$(deadline_after)
    until [[ $(rex-agents list-agents --json | jq -r --arg w "$worker" '[.agents[] | select(.pane == $w)][0].state // "unknown"') != blocked ]]; do
      ((SECONDS < deadline)) || fail "the pane stayed blocked after respond"
      sleep 2
    done
  fi
  rex-agents close-window -w "$worker"
else
  result="$run_dir/orch.log"
  : >"$result"
  step "real orchestrator: queue the brief"
  # Everything the orchestrator needs, on one line: a newline would submit it early.
  start_flags=
  for a in ${START_ARGS[@]+"${START_ARGS[@]}"}; do start_flags+=" $(shq "$a")"; done
  worker_cmd="rex-agents start-agent $harness --name $worker_name --cwd $(shq "$wt_path") --json --$start_flags"
  brief="This is an automated test of the handing-off loop. Never press a key in the worker's pane; only use rex-agents queue and read-agent-messages. After each step end your turn and wait to be woken by a line about unread mail. Append one line to $result at each milestone, using echo. Step 1: run: $worker_cmd  and note the pane id in its JSON output; append 'started'. Step 2: run: rex-agents queue -w PANE $(shq "$plan_text")  then end your turn. Step 3: when woken, run: rex-agents read-agent-messages --unread  When it shows a message starting PLAN: append 'plan-read', run: rex-agents queue -w PANE $(shq "$go_text")  then end your turn. Step 4: when woken and the unread mail starts DONE: append 'done-read'. Then start in the background with your Bash tool's run_in_background: rex-agents wait-for agent-state -w PANE --until blocked --timeout $timeout_ms  and run: rex-agents queue -w PANE $(shq "$BLOCK_PROMPT")  When the background wait returns, append 'blocked-caught' and stop. Here PANE is the worker pane id from step 1. Mail is sent to $orch, which is your own pane."
  rex-agents queue -w "$orch" "$brief"

  for milestone in started plan-read done-read blocked-caught; do
    step "orchestrator milestone: $milestone"
    deadline=$(deadline_after)
    until grep -qx "$milestone" "$result"; do
      ((SECONDS < deadline)) || fail "orchestrator never recorded '$milestone' within ${timeout_ms}ms"
      sleep 3
    done
  done

  ran_this_build "$orch" "the orchestrator"
  worker=$(rex-agents list-agents --json | jq -r --arg n "$worker_name" '[.agents[] | select(.label == $n)][0].pane // empty')
  [[ -n $worker ]] && ran_this_build "$worker" "the worker"

  step "audit: two wake lines typed into the orchestrator at rest"
  need_audit
  woken=$(jq -s --arg p "$orch" '[.[] | select(.action == "wake" and .pane.pane == $p and (.state_before | IN("idle", "done")))] | length' "$audit")
  ((woken >= 2)) || fail "expected two wake lines typed into the orchestrator while at rest, found $woken"
  check_audit_blocked
  [[ -z $worker ]] || rex-agents close-window -w "$worker" || true
  rex-agents close-window -w "$orch" || true
fi

rm -rf "$run_dir"
echo "PASS [$harness] ($mode orchestrator)"
