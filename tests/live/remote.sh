#!/usr/bin/env bash
# The handing-off loop across two machines: the fake orchestrator here, a Claude
# worker on HOST. See docs/DESIGN-remote.md section 8, step 6.
# Usage: remote.sh HOST, where HOST is what rex -S takes for the other machine.
#
# This machine's own server, as HOST reaches it, is its tailnet name, or
# REX_AGENTS_E2E_SELF_SERVER. The committed HEAD of this checkout is sent to
# HOST through rex run, so HOST needs Go, rex and a logged-in claude, and no
# checkout or ssh. HOST finds them on the PATH its Rex server gives, the login
# shell's, unless these name them by absolute path on HOST:
#   REX_AGENTS_E2E_HOST_GO      the go HOST builds with
#   REX_AGENTS_E2E_HOST_CLAUDE  the claude HOST's worker runs, as
#                               agents.claude.command in HOST's run config
# REX_AGENTS_E2E_GO names the go this machine builds with, when it is not on PATH.
#
# Exit status: 0 pass, 1 fail, 2 usage, 3 BLOCKED (a login or trust prompt the
# person must answer).
set -euo pipefail
[[ ${REX_AGENTS_LIVE:-} == 1 ]] || {
  echo "$(basename "$0") starts a real agent on another machine, and spends its tokens. Set REX_AGENTS_LIVE=1 to run it." >&2
  exit 2
}
(($# == 1)) || { echo "usage: remote.sh HOST" >&2; exit 2; }
host_server=$1
here=$(cd "$(dirname "$0")" && pwd)
repo_root=$(cd "$here/../.." && pwd)
go_here=${REX_AGENTS_E2E_GO:-}
host_go=${REX_AGENTS_E2E_HOST_GO:-}
host_claude=${REX_AGENTS_E2E_HOST_CLAUDE:-}
for v in "$go_here" "$host_go" "$host_claude"; do
  [[ -z $v || $v == /* ]] || { echo "'$v': REX_AGENTS_E2E_GO, REX_AGENTS_E2E_HOST_GO and REX_AGENTS_E2E_HOST_CLAUDE take absolute paths" >&2; exit 2; }
done
for tool in jq git rex base64 "${go_here:-go}"; do
  command -v "$tool" >/dev/null || { echo "$tool is not on PATH" >&2; exit 2; }
done
# HOST gets the committed HEAD; this machine builds the working tree.
[[ -z $(git -C "$repo_root" status --porcelain) ]] || { echo "$repo_root has uncommitted changes; commit them so both machines build the same tree" >&2; exit 2; }
self_server=${REX_AGENTS_E2E_SELF_SERVER:-$(rex server status --json | jq -r '.tailscale.dns_name // empty')}
[[ -n $self_server ]] || { echo "this Rex server has no tailnet name; set REX_AGENTS_E2E_SELF_SERVER to what HOST's rex -S reaches it by" >&2; exit 2; }

# shellcheck source=/dev/null
source "$here/harness/claude.env"
# shellcheck source=SCRIPTDIR/remote-lib.sh
source "$here/remote-lib.sh"

here_name=e2e-orch
there_name=e2e-worker
root=${REX_AGENTS_E2E_ROOT:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents-e2e}
timeout_ms=${REX_AGENTS_E2E_TIMEOUT_MS:-300000}
run_id="e2e-remote-$(date +%s)-$$"
run_dir="$root/$run_id"
lw="$run_dir/bin/rex-agents"
log="$run_dir/typed.log"
# Under Linux's 128 KiB limit on one argument.
chunk=98304
session='' hsess='' hrun='' hw='' hwatch='' watcher='' waiter='' orch='' worker='' wpane=''
# Set once this run made its run directory on that machine: an existing one
# fails the run, so the sweeps by run id below touch only this run's things.
own_here=0 own_host=0
passed=0
mkdir -p "$root"
mkdir "$run_dir" || { echo "$run_dir already exists" >&2; exit 1; }
own_here=1
: >"$log"

keep_evidence() {
  local d="$run_dir/fail" f
  mkdir -p "$d"
  if [[ -n $worker ]]; then
    { "$lw" capture-pane -w "$worker" --lines 200 2>&1 || echo "capture-pane exit $?"; } >"$d/worker-pane.txt"
    { "$lw" queue ls -w "$worker" 2>&1 || echo "queue ls exit $?"; } >"$d/worker-queue.txt"
  fi
  if [[ -n $orch ]]; then
    { "$lw" read-agent-messages -w "$orch" --unread --json 2>&1 || echo "read-agent-messages exit $?"; } >"$d/orch-unread.json"
  fi
  cp -- "$run_dir/state/audit.jsonl" "$d/audit.jsonl" 2>/dev/null || true
  if [[ -n $hrun ]]; then
    for f in state/audit.jsonl watch.log invocations.log; do
      host_file "$hrun/$f" >"$d/host-${f##*/}" 2>&1 || true
    done
  fi
  echo "evidence kept in $d; HOST keeps ${hrun:-nothing}" >&2
}

fail() {
  echo "FAIL [remote $host_server]: $*" >&2
  keep_evidence
  [[ -f $run_dir/fail/worker-pane.txt ]] && { echo "-- worker-pane.txt"; tail -30 "$run_dir/fail/worker-pane.txt"; } >&2
  exit 1
}
blocked() { echo "BLOCKED [remote $host_server]: $*" >&2; exit 3; }
step() { echo "== $*"; }

# remove_host_run removes HOST's run dir once its watcher, which writes there,
# has exited. Its session is gone by then, so this needs one of its own.
remove_host_run() {
  local rm_sess
  rm_sess=$(new_session "$host_server" "$run_id-rm") || { echo "$hrun stays on $host_server" >&2; return 0; }
  hsess=$rm_sess
  on_host sh -c 'p=$(cat "$1/watcher.pid" 2>/dev/null); i=0
    while [ -n "$p" ] && kill -0 "$p" 2>/dev/null && [ $i -lt 50 ]; do sleep 0.2; i=$((i + 1)); done
    if [ -n "$p" ] && kill -0 "$p" 2>/dev/null; then exit 1; fi
    rm -rf -- "$1"' sh "$hrun" >/dev/null 2>&1 || echo "$hrun stays on $host_server" >&2
  rex -S "$host_server" session kill "$rm_sess" >/dev/null 2>&1 || true
}

# HOST's sessions go before this machine's recv sessions are swept: until then
# its worker and watcher can still make one here through the Peer.
cleanup() {
  if [[ -n $waiter ]]; then kill "$waiter" 2>/dev/null || true; fi
  if [[ -n $watcher ]]; then
    kill "$watcher" 2>/dev/null || true
    wait "$watcher" 2>/dev/null || true
  fi
  if [[ -n $session ]]; then rex session kill "$session" >/dev/null 2>&1 || true; fi
  if [[ -n $hsess ]]; then rex -S "$host_server" session kill "$hsess" >/dev/null 2>&1 || true; fi
  if ((own_host)); then
    kill_label "$host_server" "$run_id-recv"
    if ((passed)); then remove_host_run; fi
  fi
  if ((own_here)); then kill_label "" "$run_id-recv"; fi
  if ((passed)); then rm -rf -- "$run_dir"; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

shq() { printf "'%s'" "${1//\'/\'\\\'\'}"; }
deadline_after() { echo $((SECONDS + timeout_ms / 1000)); }

step "a session on $host_server; send HEAD there"
hsess=$(new_session "$host_server" "$run_id") || fail "no session on $host_server"
hroot=$(on_host sh -c 'echo "REX_AGENTS_E2E_ROOT=${REX_AGENTS_E2E_ROOT:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents-e2e}"' | marker_value ROOT) ||
  fail "could not read the e2e root on $host_server"
# The worker runs the wrapper under this path unquoted, so --allowedTools matches it.
[[ $hroot =~ ^/[A-Za-z0-9._/-]+$ ]] || fail "the e2e root on $host_server is not a plain absolute path: '$hroot'"
hrun="$hroot/$run_id"
on_host sh -c 'mkdir -p -- "$1" && mkdir -- "$2" "$2/src"' sh "$hroot" "$hrun" >/dev/null ||
  fail "could not make $hrun on $host_server; it may exist already"
own_host=1
b64=$(git -C "$repo_root" archive --format=tar.gz HEAD | base64 | tr -d '\n')
for ((i = 0; i < ${#b64}; i += chunk)); do
  on_host sh -c 'printf %s "$2" >>"$1"' sh "$hrun/src.b64" "${b64:i:chunk}" >/dev/null || fail "sending HEAD to $host_server"
done

step "remote-setup.sh on $host_server"
out=$(on_host sh -c 'base64 --decode <"$1/src.b64" | tar -xzf - -C "$1/src" && rm -f -- "$1/src.b64" &&
  exec bash "$1/src/tests/live/remote-setup.sh" "$2" "$3" "$4" "$5" "$6" "$7" "$8"' \
  sh "$hrun" "$run_id" "$there_name" "$here_name" "$self_server" "$lw" "$host_go" "$host_claude") || fail "remote-setup.sh on $host_server: $out"
hw=$(marker_value WRAPPER <<<"$out")
[[ $(marker_value RUN_DIR <<<"$out") == "$hrun" && $hw == "$hrun/bin/rex-agents" ]] ||
  fail "remote-setup.sh on $host_server did not report the wrapper $hrun/bin/rex-agents: $out"

step "remote-setup.sh here"
out=$(REX_AGENTS_E2E_ROOT=$root bash "$here/remote-setup.sh" "$run_id" "$here_name" "$there_name" "$host_server" "$hw" "$go_here") ||
  fail "remote-setup.sh here: $out"
[[ $(marker_value WRAPPER <<<"$out") == "$lw" ]] || fail "remote-setup.sh here made no wrapper at $lw: $out"

step "a watcher on each machine"
"$lw" watch >"$run_dir/watch.log" 2>&1 &
watcher=$!
made=$(rex -S "$host_server" run -s "$hsess" --focus=false --label e2e-watcher --json -- \
  sh -c 'echo $$ >"$3"; exec "$1" watch >>"$2" 2>&1' sh "$hw" "$hrun/watch.log" "$hrun/watcher.pid")
hwatch=$(jq -er '.block_ids[0]' <<<"$made") || fail "no watcher block on $host_server: $made"
sleep 2
kill -0 "$watcher" 2>/dev/null || fail "the watcher here exited: $(cat "$run_dir/watch.log")"
rex -S "$host_server" capture -s "$hsess" -b "$hwatch" >/dev/null 2>&1 ||
  fail "the watcher on $host_server exited: $(host_file "$hrun/watch.log")"

step "the fake orchestrator here"
session=$(new_session "" "$run_id" -c "$root") || fail "no session here"
orch=$(rex window new orchestrator -s "$session" -c "$root" --focus=false --json \
  -- "$here/fake-orchestrator" "$log" | jq -er '.block_ids[0]')
export REX_BLOCK="$orch"

step "start-agent claude --host $there_name"
# The worker reaches rex-agents only by the wrapper's path, which is not on the
# PATH its pane gets from HOST's server.
started=$("$lw" start-agent claude --host "$there_name" --session "$hsess" --name "$run_id" --cwd "$hrun/work" --json \
  -- --permission-mode default --allowedTools "Bash($hw:*)" || true)
case $(jq -r '.outcome // empty' <<<"$started" 2>/dev/null) in
  ready) ;;
  trust_prompt) blocked "the worker on $host_server shows a trust prompt the run's config did not accept" ;;
  not_logged_in) blocked "claude on $host_server is not logged in" ;;
  *) fail "start-agent on $host_server: $started" ;;
esac
wpane=$(jq -er .pane <<<"$started")
worker="$wpane@$there_name"

mail_cmd() { printf '%s send-agent-message -w %s --subject %s %s' "$hw" "$orch@$here_name" "$(shq "$run_id $1")" "$(shq "$1: e2e")"; }
plan_text="This is an automated test. Load no skill and run nothing else. Run exactly: $(mail_cmd PLAN)  Then stop and wait."
go_text="Plan approved, go ahead. Load no skill and run nothing else. Run exactly: $(mail_cmd DONE)"

expect_mail() { # $1 = prefix the body must start with
  local deadline got
  deadline=$(deadline_after)
  while ((SECONDS < deadline)); do
    got=$("$lw" read-agent-messages -w "$orch" --unread --json)
    if jq -e --arg p "$1" --arg h "$there_name" 'any(.messages[]; (.body | startswith($p)) and .from.host == $h)' <<<"$got" >/dev/null; then
      return 0
    fi
    sleep 2
  done
  fail "no '$1' mail from the worker on $host_server within ${timeout_ms}ms"
}

worker_state() {
  "$lw" list-agents --host "$there_name" --json | jq -r --arg w "$wpane" '[.agents[] | select(.pane == $w)][0].state // "unknown"'
}

step "queue the brief; expect PLAN mail and a wake line"
"$lw" queue -w "$worker" "$plan_text"
deadline=$(deadline_after)
until grep -q 'unread message' "$log"; do
  ((SECONDS < deadline)) || fail "orchestrator was not woken"
  sleep 2
done
grep -q 'PLAN: e2e' "$log" && fail "wake line carried the message body"
expect_mail 'PLAN:'

step "go ahead; expect DONE mail"
"$lw" queue -w "$worker" "$go_text"
expect_mail 'DONE:'
on_host grep -q -F -- "$wpane"$'\t' "$hrun/invocations.log" >/dev/null ||
  fail "the worker never ran this run's build on $host_server"
grep -q -F $'\t'"receive --from-host $there_name" "$run_dir/invocations.log" ||
  fail "the mail did not arrive through this run's build here"

step "background wait catches blocked; peek-prompt and respond from here"
"$lw" wait-for agent-state -w "$worker" --until blocked --timeout "$timeout_ms" --json >"$run_dir/wait.json" &
waiter=$!
"$lw" queue -w "$worker" "$BLOCK_PROMPT"
st=0
wait "$waiter" || st=$?
waiter=''
((st == 0)) || fail "wait-for did not see the worker go blocked: $(cat "$run_dir/wait.json")"
prompt=$("$lw" peek-prompt -w "$worker" --json)
id=$(jq -er '.prompt.id' <<<"$prompt") || fail "peek-prompt found no options: $prompt"
n=$(jq -er --arg re "$DENY_LABEL" '[.prompt.options[] | select(.label | test($re))][0].n' <<<"$prompt") ||
  fail "no option matches $DENY_LABEL: $prompt"
"$lw" respond -w "$worker" "$n" --prompt "$id" || fail "respond refused"
deadline=$(deadline_after)
until [[ $(worker_state) != blocked ]]; do
  ((SECONDS < deadline)) || fail "the worker stayed blocked after respond"
  sleep 2
done

step "audit: no typing into a blocked pane on $host_server"
audit=$(host_file "$hrun/state/audit.jsonl") || fail "no audit.jsonl on $host_server: its watcher typed nothing"
if jq -e 'select(.action | IN("type", "wake")) | select(.state_before | IN("blocked", "error", "unknown"))' <<<"$audit" >/dev/null; then
  fail "audit.jsonl on $host_server records typing into a blocked, error or unknown pane"
fi

step "close the worker from here"
"$lw" close-window -w "$worker" || fail "close-window -w $worker"

passed=1
echo "PASS [remote $host_server]"
