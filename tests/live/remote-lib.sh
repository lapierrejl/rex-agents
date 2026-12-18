# shellcheck shell=bash disable=SC2154
# Sourced by remote.sh and remote-reply.sh: commands on another machine's Rex
# server through rex -S. Needs $host_server; on_host also needs $hsess, a
# session on it.

# new_session prints the id of a new session labelled $2 on server $1 ("" =
# this one); further arguments go to rex new. If rex made it but its output
# does not parse, it is killed by its exact label so nothing is left.
new_session() {
  local made id srv=$1 label=$2 server=()
  shift 2
  [[ -z $srv ]] || server=(-S "$srv")
  made=$(rex ${server[@]+"${server[@]}"} new "$label" "$@" --json) || return 1
  id=$(jq -er .session_id <<<"$made" 2>/dev/null) || {
    kill_label "$srv" "$label"
    echo "rex new $label: unreadable output: $made" >&2
    return 1
  }
  echo "$id"
}

# kill_label removes every session labelled $2 on server $1 ("" = this one).
kill_label() {
  local id server=()
  [[ -z $1 ]] || server=(-S "$1")
  for id in $(rex ${server[@]+"${server[@]}"} ls --json 2>/dev/null | jq -r --arg l "$2" '.sessions[] | select(.label == $l) | .session_id'); do
    rex ${server[@]+"${server[@]}"} session kill "$id" >/dev/null 2>&1 || true
  done
}

# on_host runs a command on HOST in session $hsess and prints its screen, since
# rex run returns only the exit status. Returns that status.
on_host() {
  local made st=0 block
  made=$(rex -S "$host_server" run -s "$hsess" --focus=false --keep-open --label e2e-remote --json --wait -- "$@") || st=$?
  block=$(jq -r '.block_ids[0] // empty' <<<"$made" 2>/dev/null || true)
  if [[ -z $block ]]; then
    echo "rex -S $host_server run made no block (exit $st)" >&2
    return 1
  fi
  rex -S "$host_server" capture -s "$hsess" -b "$block" --trim --unwrap || true
  rex -S "$host_server" block close -s "$hsess" "$block" >/dev/null 2>&1 || true
  return "$st"
}

# marker_value reads NAME's value from a REX_AGENTS_E2E_NAME=value line on stdin,
# the last when there are several.
marker_value() { sed -n "s/^REX_AGENTS_E2E_$1=//p" | tail -n 1; }

# host_file prints a file on HOST byte for byte. It travels as one base64 line,
# because a terminal renders tabs and control characters as it likes.
host_file() {
  local out
  out=$(on_host sh -c '[ -f "$1" ] || exit 1; printf "REX_AGENTS_E2E_FILE=%s\n" "$(base64 <"$1" | tr -d "\n")"' sh "$1") || return 1
  marker_value FILE <<<"$out" | base64 --decode
}
