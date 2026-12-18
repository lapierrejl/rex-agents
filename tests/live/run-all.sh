#!/usr/bin/env bash
# Runs loop.sh for every harness and prints one result per harness. Exit
# status is non-zero unless every harness passed. SKIPPED-NO-BLOCK is not a
# pass: it means the loop passed but the harness never reported blocked.
set -uo pipefail
[[ ${REX_AGENTS_LIVE:-} == 1 ]] || {
  echo "$(basename "$0") starts real agents and a real Rex session, and spends their tokens. Set REX_AGENTS_LIVE=1 to run it." >&2
  exit 2
}
here=$(cd "$(dirname "$0")" && pwd)
status=0
results=()
for h in claude omp codex; do
  bash "$here/loop.sh" "$h"
  case $? in
    0) r=PASS ;;
    3) r=BLOCKED; status=1 ;;
    4) r=SKIPPED-NO-BLOCK; status=1 ;;
    *) r=FAIL; status=1 ;;
  esac
  results+=("$h: $r")
done
printf '\n== results\n%s\n' "${results[@]}"
exit "$status"
