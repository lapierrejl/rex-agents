#!/usr/bin/env bash
# Does a reply line of about 6 MiB come back whole over the path the Peer uses:
# rex -S HOST run --keep-open, then capture --trim --unwrap? The line is a reply
# whose stdout is CHARS control characters (default 1048576, the default
# limits.remote_reply_bytes), each escaped as \u0001. See docs/DESIGN-remote.md
# section 1.
# Usage: remote-reply.sh HOST [CHARS]. Exit status: 0 whole, 1 not, 2 usage.
set -euo pipefail
[[ ${REX_AGENTS_LIVE:-} == 1 ]] || {
  echo "$(basename "$0") runs a command on another machine's Rex server. Set REX_AGENTS_LIVE=1 to run it." >&2
  exit 2
}
(($# == 1 || $# == 2)) || { echo "usage: remote-reply.sh HOST [CHARS]" >&2; exit 2; }
host_server=$1
chars=${2:-1048576}
[[ $chars =~ ^[1-9][0-9]*$ ]] || { echo "CHARS '$chars': a positive whole number" >&2; exit 2; }
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=SCRIPTDIR/remote-lib.sh
source "$here/remote-lib.sh"

label="e2e-reply-$(date +%s)-$$"
hsess=''
# shellcheck disable=SC2329 # run by the EXIT trap
cleanup() {
  if [[ -n $hsess ]]; then rex -S "$host_server" session kill "$hsess" >/dev/null 2>&1 || true; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

hsess=$(new_session "$host_server" "$label") || { echo "no session on $host_server" >&2; exit 1; }
prefix='{"rex_agents_reply":1,"exit":0,"stdout":"'
suffix='","stderr":""}'
want=$((${#prefix} + 6 * chars + ${#suffix}))
started=$SECONDS
out=$(on_host sh -c 'printf %s "$2"; yes "\\u0001" | head -n "$1" | tr -d "\n"; printf "%s\n" "$3"' \
  sh "$chars" "$prefix" "$suffix") || { echo "the command on $host_server failed" >&2; exit 1; }
took=$((SECONDS - started))
line=$(grep -F -- "$prefix" <<<"$out" | tail -n 1 || true)
if [[ ${#line} -eq $want ]] &&
  jq -e --argjson n "$chars" '.stdout | length == $n and (explode | unique) == [1]' <<<"$line" >/dev/null 2>&1; then
  echo "WHOLE: a $want-byte reply line came back from $host_server in about ${took}s"
  exit 0
fi
echo "NOT WHOLE: expected one $want-byte reply line from $host_server, got ${#line} bytes (${took}s)" >&2
exit 1
