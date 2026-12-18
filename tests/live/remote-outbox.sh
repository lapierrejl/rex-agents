#!/usr/bin/env bash
# Mail held while the other machine is unreachable, then delivered once.
# See docs/DESIGN-remote.md section 8, step 7. No agent runs: a plain pane on
# HOST receives the mail, so no tokens are spent.
# Usage: remote-outbox.sh HOST, where HOST is what rex -S takes for the other
# machine. HOST needs Go and rex on the PATH its Rex server gives, or
# REX_AGENTS_E2E_HOST_GO naming its go; REX_AGENTS_E2E_GO names this machine's.
#
# A person makes HOST unreachable when the script prints "== PERSON: make
# HOST unreachable", for example by taking it off the network, and brings it
# back at "== PERSON: bring HOST back". Stopping HOST's Rex server does not last
# where a service keeps the server running: it is back within seconds. The
# script changes nothing on HOST's network or server; it waits up to
# REX_AGENTS_E2E_PERSON_S seconds (default 900) for each step. Every call to
# HOST while it is unreachable is bounded, whether it fails at once or hangs.
# Measurements go to stdout as "M1 ...", "M2 ...", "M3 ..." and "BACK ..."
# lines.
#
# REX_AGENTS_E2E_DRY_RUN=1 needs no person and leaves HOST alone: the held mail
# goes to a second machine name whose server is REX_AGENTS_E2E_DRY_SERVER
# (default one that does not resolve; an address that drops packets makes
# calls hang instead), and "bring back" points that name at HOST and restarts
# the watcher here. Its M lines measure nothing.
#
# Exit status: 0 pass, 1 fail, 2 usage.
set -euo pipefail
[[ ${REX_AGENTS_LIVE:-} == 1 ]] || {
  echo "$(basename "$0") needs a person to make another machine unreachable. Set REX_AGENTS_LIVE=1 to run it." >&2
  exit 2
}
(($# == 1)) || { echo "usage: remote-outbox.sh HOST" >&2; exit 2; }
host_server=$1
here=$(cd "$(dirname "$0")" && pwd)
repo_root=$(cd "$here/../.." && pwd)
go_here=${REX_AGENTS_E2E_GO:-}
host_go=${REX_AGENTS_E2E_HOST_GO:-}
person_s=${REX_AGENTS_E2E_PERSON_S:-900}
dry=${REX_AGENTS_E2E_DRY_RUN:-0}
[[ $dry == 0 || $dry == 1 ]] || { echo "REX_AGENTS_E2E_DRY_RUN '$dry': 0 or 1" >&2; exit 2; }
for v in "$go_here" "$host_go"; do
  [[ -z $v || $v == /* ]] || { echo "'$v': REX_AGENTS_E2E_GO and REX_AGENTS_E2E_HOST_GO take absolute paths" >&2; exit 2; }
done
[[ $person_s =~ ^[1-9][0-9]*$ ]] || { echo "REX_AGENTS_E2E_PERSON_S '$person_s': a whole number of seconds" >&2; exit 2; }
for tool in jq git rex base64 perl pgrep "${go_here:-go}"; do
  command -v "$tool" >/dev/null || { echo "$tool is not on PATH" >&2; exit 2; }
done
[[ -z $(git -C "$repo_root" status --porcelain) ]] || { echo "$repo_root has uncommitted changes; commit them so both machines build the same tree" >&2; exit 2; }
self_server=${REX_AGENTS_E2E_SELF_SERVER:-$(rex server status --json | jq -r '.tailscale.dns_name // empty')}
[[ -n $self_server ]] || { echo "this Rex server has no tailnet name; set REX_AGENTS_E2E_SELF_SERVER" >&2; exit 2; }

# shellcheck source=SCRIPTDIR/remote-lib.sh
source "$here/remote-lib.sh"

here_name=e2e-orch
there_name=e2e-worker
inbox=e2e-inbox
# The machine name the held mail goes to: HOST's, or in a dry run one that
# reaches nothing until "bring back".
held_name=$there_name dry_server=${REX_AGENTS_E2E_DRY_SERVER:-e2e-dry-unreachable.invalid}
[[ -n $dry_server && $dry_server != *[\"\\[:space:][:cntrl:]]* ]] || { echo "REX_AGENTS_E2E_DRY_SERVER '$dry_server': no quote, backslash or space" >&2; exit 2; }
((dry == 0)) || held_name=e2e-dry
root=${REX_AGENTS_E2E_ROOT:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents-e2e}
run_id="e2e-outbox-$(date +%s)-$$"
run_dir="$root/$run_id"
lw="$run_dir/bin/rex-agents"
chunk=98304
session='' hsess='' hrun='' watcher='' m2pid='' m3pid=''
own_here=0 own_host=0 passed=0
mkdir -p "$root"
mkdir "$run_dir" || { echo "$run_dir already exists" >&2; exit 1; }
own_here=1

fail() {
  echo "FAIL [outbox $host_server]: $*" >&2
  cp -- "$run_dir/state/audit.jsonl" "$run_dir/audit.jsonl.kept" 2>/dev/null || true
  echo "evidence kept in $run_dir; HOST keeps ${hrun:-nothing}" >&2
  exit 1
}
step() { echo "== $*"; }
now_ms() { perl -MTime::HiRes=time -e 'printf "%d\n", time * 1000'; }

# down_server is the server watched for being unreachable: HOST, or in a dry
# run the one that never answers. up and gone bound each probe to 5 s.
down_server=$host_server
((dry == 0)) || down_server=$dry_server
up() { rex -S "$host_server" --timeout 5s ls --json >/dev/null 2>&1; }
gone() { ! rex -S "$down_server" --timeout 5s ls --json >/dev/null 2>&1; }

# kill_tree ends pid $1 and everything under it: a subshell killed alone
# leaves the rex it waits on running.
kill_tree() {
  local c
  for c in $(pgrep -P "$1" 2>/dev/null); do kill_tree "$c"; done
  kill "$1" 2>/dev/null || true
}
ended() { ! kill -0 "$1" 2>/dev/null; }

# bounded SECS CMD... runs CMD, killed by SIGALRM (exit 142) after SECS: rex's
# own --timeout bounds connecting, not a stream already open.
bounded() { perl -e 'alarm shift; exec @ARGV or die "$ARGV[0]: $!\n"' "$@"; }

# wait_until runs "$@" every second until it succeeds, for up to person_s.
wait_until() {
  local deadline=$((SECONDS + person_s))
  until "$@"; do
    ((SECONDS < deadline)) || return 1
    sleep 1
  done
}

# The run's sessions: labelled with its id, alone or followed by "-".
# shellcheck disable=SC2016 # a jq program, with jq variables
run_sessions='.sessions[] | (.label // "") as $l | select($l == $p or ($l | startswith($p + "-")))'

# Every session of this run on HOST, whether this run made it or Rex brought
# it back after HOST was unreachable.
kill_host_run_sessions() {
  local id
  for id in $(rex -S "$host_server" ls --json 2>/dev/null | jq -r --arg p "$run_id" "$run_sessions | .session_id"); do
    rex -S "$host_server" session kill "$id" >/dev/null 2>&1 || true
  done
}

cleanup() {
  for p in "$m2pid" "$m3pid"; do
    if [[ -n $p ]]; then kill_tree "$p"; fi
  done
  stop_watcher
  if [[ -n $session ]]; then rex session kill "$session" >/dev/null 2>&1 || true; fi
  if ((own_host)) && up; then
    if ((passed)); then
      hsess=$(new_session "$host_server" "$run_id-rm") &&
        on_host rm -rf -- "$hrun" >/dev/null 2>&1 || echo "$hrun stays on $host_server" >&2
    fi
    kill_host_run_sessions
    kill_label "$host_server" "$run_id-recv"
  elif ((own_host)); then
    echo "$host_server does not answer: this run's sessions and $hrun stay there. Once it answers, run here:" >&2
    printf '  rex -S %q ls --json | jq -r --arg p %q %q | xargs -n 1 rex -S %q session kill\n' \
      "$host_server" "$run_id" "$run_sessions | .session_id" "$host_server" >&2
    echo "  and on $host_server: rm -rf -- $(printf %q "$hrun")" >&2
  fi
  if ((own_here)); then kill_label "" "$run_id-recv"; fi
  if ((passed)); then rm -rf -- "$run_dir"; fi
}
stop_watcher() {
  if [[ -n $watcher ]]; then
    kill_tree "$watcher"
    wait "$watcher" 2>/dev/null || true
    watcher=''
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

up || fail "$host_server does not answer rex -S ls"

step "a session on $host_server; send HEAD there"
hsess=$(new_session "$host_server" "$run_id") || fail "no session on $host_server"
hroot=$(on_host sh -c 'echo "REX_AGENTS_E2E_ROOT=${REX_AGENTS_E2E_ROOT:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents-e2e}"' | marker_value ROOT) ||
  fail "could not read the e2e root on $host_server"
[[ $hroot =~ ^/[A-Za-z0-9._/-]+$ ]] || fail "the e2e root on $host_server is not a plain absolute path: '$hroot'"
hrun="$hroot/$run_id"
on_host sh -c 'mkdir -p -- "$1" && mkdir -- "$2" "$2/src" "$2/m3"' sh "$hroot" "$hrun" >/dev/null ||
  fail "could not make $hrun on $host_server; it may exist already"
own_host=1
b64=$(git -C "$repo_root" archive --format=tar.gz HEAD | base64 | tr -d '\n')
for ((i = 0; i < ${#b64}; i += chunk)); do
  on_host sh -c 'printf %s "$2" >>"$1"' sh "$hrun/src.b64" "${b64:i:chunk}" >/dev/null || fail "sending HEAD to $host_server"
done

step "remote-setup.sh on $host_server and here"
out=$(on_host sh -c 'base64 --decode <"$1/src.b64" | tar -xzf - -C "$1/src" && rm -f -- "$1/src.b64" &&
  exec bash "$1/src/tests/live/remote-setup.sh" "$2" "$3" "$4" "$5" "$6" "$7"' \
  sh "$hrun" "$run_id" "$there_name" "$here_name" "$self_server" "$lw" "$host_go") || fail "remote-setup.sh on $host_server: $out"
hw=$(marker_value WRAPPER <<<"$out")
[[ $hw == "$hrun/bin/rex-agents" ]] || fail "remote-setup.sh on $host_server made no wrapper: $out"
out=$(REX_AGENTS_E2E_ROOT=$root bash "$here/remote-setup.sh" "$run_id" "$here_name" "$there_name" "$host_server" "$hw" "$go_here") ||
  fail "remote-setup.sh here: $out"
[[ $(marker_value WRAPPER <<<"$out") == "$lw" ]] || fail "remote-setup.sh here made no wrapper at $lw: $out"
# Short delays, so a round fails within seconds of the held send and the
# round after HOST is back comes within 20 s.
printf '\n[timing]\n  outbox_retry = "5s"\n  outbox_retry_max = "20s"\n' >>"$run_dir/config.toml"
if ((dry)); then
  printf '\n[hosts.%s]\n  server = "%s"\n  program = ["%s"]\n' "$held_name" "$dry_server" "$hw" >>"$run_dir/config.toml"
fi
"$lw" config show >/dev/null || fail "the run's config does not load"

step "an inbox pane on $host_server, a sender pane here"
made=$(rex -S "$host_server" run -s "$hsess" --focus=false --label "$inbox" --json -- sh -c 'exec sleep 86400') ||
  fail "no inbox pane on $host_server: $made"
session=$(new_session "" "$run_id") || fail "no session here"
REX_BLOCK=$(rex window new sender -s "$session" --focus=false --json -- sh -c 'exec sleep 86400' | jq -er '.block_ids[0]') ||
  fail "no sender pane here"
export REX_BLOCK

step "mail goes straight through while $host_server is up"
out=$("$lw" send-agent-message -w "$inbox@$there_name" --subject "$run_id direct" "direct: e2e") || fail "direct send: $out"
[[ $out == sent* ]] || fail "direct send was not delivered at once: $out"

step "M2: a run --wait holding its block on $host_server"
m2sess=$(new_session "$host_server" "$run_id-m2") || fail "no M2 session"
(
  t0=$(now_ms) st=0
  made=$(rex -S "$host_server" run -s "$m2sess" --focus=false --keep-open --json --wait -- sleep 3600) || st=$?
  echo "$st $(($(now_ms) - t0)) $(jq -r '.block_ids[0] // empty' <<<"$made" 2>/dev/null)" >"$run_dir/m2"
) &
m2pid=$!
m3sess=$(new_session "$host_server" "$run_id-m3") || fail "no M3 session"

# M3: runs one after another until HOST stops answering. Each touches its own
# file on HOST; once HOST is back, a run that got no block id but whose file
# exists started its command. It stops by itself if the script is gone or the
# person never acts.
m3_loop() {
  local i=0 st made stop=$((SECONDS + person_s + 60))
  : >"$run_dir/m3"
  while ((SECONDS < stop)) && kill -0 $$ 2>/dev/null; do
    i=$((i + 1)) st=0
    echo "$i" >"$run_dir/m3.cur"
    made=$(rex -S "$host_server" run -s "$m3sess" --focus=false --json --wait -- sh -c 'touch "$1"' sh "$hrun/m3/$i" 2>/dev/null) || st=$?
    echo "$i $st $(jq -r '.block_ids[0] // empty' <<<"$made" 2>/dev/null)" >>"$run_dir/m3"
    if ((st != 0)) && gone; then return 0; fi
    sleep 0.5
  done
}

step "PERSON: make $host_server unreachable now; the script waits until it stops answering"
m3_loop &
m3pid=$!
if ((dry)); then sleep 3; fi
wait_until gone || fail "$host_server still answers after ${person_s}s: it was not made unreachable"
down_at=$(date +%s)

# Each M1 call is bounded by rex's own connect timeout (default 10 s) when
# HOST drops packets, and by bounded beyond that.
step "M1: calls while $host_server is unreachable"
for cmd in ls run; do
  for n in 1 2 3; do
    t0=$(now_ms) st=0
    if [[ $cmd == ls ]]; then
      err=$(bounded 30 rex -S "$down_server" ls --json 2>&1 >/dev/null) || st=$?
    else
      err=$(bounded 30 rex -S "$down_server" run -s "$hsess" --focus=false --json --wait -- true 2>&1 >/dev/null) || st=$?
    fi
    echo "M1 $cmd #$n: exit $st after $(($(now_ms) - t0)) ms: $(head -n 1 <<<"$err")"
  done
done

# A run whose stream was open when HOST went away may hang rather than fail:
# that is itself the measurement. M2 and M3 get 60 s from the moment HOST was
# seen gone, then are ended. A dry run ends them at once.
until ((dry || $(date +%s) - down_at >= 60)) || { ended "$m3pid" && ended "$m2pid"; }; do sleep 1; done
if ! ended "$m3pid"; then
  cur=$(cat "$run_dir/m3.cur" 2>/dev/null || echo 0)
  kill_tree "$m3pid"
  echo "$cur hung" >>"$run_dir/m3"
  echo "M3 run #$cur was still waiting $(($(date +%s) - down_at)) s after $down_server stopped answering; ended it"
fi
m3pid=''
m2block=''
if [[ -s $run_dir/m2 ]]; then
  read -r m2st m2ms m2block <"$run_dir/m2"
  echo "M2 run: exit $m2st, $m2ms ms after it started, block ${m2block:-none}"
else
  kill_tree "$m2pid"
  echo "M2 run: still waiting $(($(date +%s) - down_at)) s after $down_server stopped answering; ended it"
fi
m2pid=''
if [[ -n $m2block ]]; then
  st=0
  err=$(bounded 30 rex -S "$host_server" capture -s "$m2sess" -b "$m2block" 2>&1 >/dev/null) || st=$?
  echo "M2 capture while unreachable: exit $st: $(head -n 1 <<<"$err")"
fi

gone || fail "$down_server answers again before the held send: it came back by itself (a stopped server that a service keeps running restarts within seconds), so nothing could be held"

step "mail while $host_server is unreachable is held"
out=$("$lw" send-agent-message -w "$inbox@$held_name" --subject "$run_id held" "held: e2e") || fail "held send exited non-zero: $out"
[[ $out == "held for $held_name:"* ]] || fail "the send was not held: $out"
echo "held send printed: $out"
id=$("$lw" outbox ls --json | jq -er --arg h "$held_name" '[.messages[] | select(.host == $h)] | if length == 1 then .[0].id else error("held: \(length)") end') ||
  fail "outbox ls does not show one held message"

# Each round is bounded by remote.timeout; the first comes as the watcher starts.
step "the watcher here retries the held mail while $down_server is unreachable"
"$lw" watch >"$run_dir/watch.log" 2>&1 &
watcher=$!
attempts() { "$lw" outbox ls --json | jq -r --arg id "$id" '[.messages[] | select(.id == $id)][0].attempts // 0'; }
deadline=$((SECONDS + 120))
until (($(attempts) >= 2)); do
  ((SECONDS < deadline)) || fail "no retry of the held mail failed within 120 s: $("$lw" outbox ls)"
  ended "$watcher" && fail "the watcher here exited: $(cat "$run_dir/watch.log")"
  sleep 1
done
echo "held mail retried while unreachable: $(attempts) attempts so far"

step "PERSON: bring $host_server back now; the script waits until it answers"
if ((dry)); then
  FROM="\"$dry_server\"" TO="\"$host_server\"" perl -pi -e 's/\Q$ENV{FROM}\E/$ENV{TO}/' "$run_dir/config.toml"
  stop_watcher
fi
wait_until up || fail "$host_server did not answer within ${person_s}s of being asked to bring it back"
echo "BACK: $host_server was unreachable $(($(date +%s) - down_at)) s"

step "what is there now that $host_server is back"
labels=$(bounded 30 rex -S "$host_server" ls --json | jq -r --arg p "$run_id" "[$run_sessions | .label] | join(\" \")") ||
  fail "rex -S $host_server ls once it was back"
echo "BACK sessions of this run on $host_server: ${labels:-none}"
if bounded 30 rex -S "$host_server" block ls -s "$hsess" --json 2>/dev/null | jq -e --arg l "$inbox" 'any(.blocks[]; .label == $l)' >/dev/null; then
  echo "BACK the inbox pane is still there"
else
  echo "BACK the inbox pane is gone; making a new one"
  hsess=$(new_session "$host_server" "$run_id-after") || fail "no session on $host_server once it was back"
  bounded 30 rex -S "$host_server" run -s "$hsess" --focus=false --label "$inbox" --json -- sh -c 'exec sleep 86400' >/dev/null ||
    fail "no inbox pane on $host_server once it was back"
fi
if [[ -n $m2block ]]; then
  st=0
  err=$(bounded 30 rex -S "$host_server" capture -s "$m2sess" -b "$m2block" 2>&1 >/dev/null) || st=$?
  echo "M2 capture once $host_server was back: exit $st: $(head -n 1 <<<"$err")"
fi
started=$(on_host sh -c 'ls "$1" | tr "\n" " " | sed "s/^/REX_AGENTS_E2E_FILE=/"' sh "$hrun/m3" | marker_value FILE) ||
  fail "listing the M3 files on $host_server"
while read -r i st block; do
  if [[ $st != 0 && -z $block ]]; then
    case " $started " in
      *" $i "*) echo "M3 run #$i: exit $st, no block id, and its command ran on $host_server" ;;
      *) echo "M3 run #$i: exit $st, no block id, and its command did not run" ;;
    esac
  elif [[ $st != 0 ]]; then
    echo "M3 run #$i: exit $st with block $block"
  fi
done <"$run_dir/m3"
echo "M3 runs made: $(wc -l <"$run_dir/m3")"

step "the watcher here delivers the held mail"
if ((dry)); then
  "$lw" watch >>"$run_dir/watch.log" 2>&1 &
  watcher=$!
fi
deadline=$((SECONDS + 120))
until [[ $("$lw" outbox ls --json | jq '.messages | length') == 0 ]]; do
  ((SECONDS < deadline)) || fail "the held mail was not delivered within 120s of HOST coming back: $("$lw" outbox ls)"
  ended "$watcher" && fail "the watcher here exited: $(cat "$run_dir/watch.log")"
  sleep 1
done
# A round removes the mail before it audits the delivery.
stop_watcher

step "delivered once"
audit="$run_dir/state/audit.jsonl"
held=$(jq -s --arg id "$id" '[.[] | select(.entry_id == $id and .action == "mail_held")] | length' "$audit") ||
  fail "unreadable $audit"
delivered=$(jq -s --arg id "$id" '[.[] | select(.entry_id == $id and .action == "mail_delivered")] | length' "$audit") ||
  fail "unreadable $audit"
((held == 1 && delivered == 1)) || fail "audit for $id: $held mail_held and $delivered mail_delivered, want 1 and 1"
got=$(on_host sh -c 'printf "REX_AGENTS_E2E_FILE=%s\n" "$("$1" read-agent-messages -w "$2" --unread --json | base64 | tr -d "\n")"' sh "$hw" "$inbox" |
  marker_value FILE | base64 --decode) || fail "reading $inbox on $host_server"
[[ -n $got ]] || fail "read-agent-messages -w $inbox on $host_server printed nothing"
n=$(jq --arg s "$run_id held" '[.messages[] | select(.subject == $s)] | length' <<<"$got") ||
  fail "unreadable mailbox on $host_server: $got"
((n == 1)) || fail "$inbox on $host_server holds $n copies of the held mail, want 1"

passed=1
echo "PASS [outbox $host_server]"
