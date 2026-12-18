#!/usr/bin/env bash
# Installs the watcher as a service through a freshly built rex-agents, with a
# throwaway label, unit directory and state directory; checks that install does
# not start it, that start and stop do, that the service manager restarts it
# after a kill, and that uninstall leaves nothing.
# Never touches an installed service of the same tool: the label is unique.
set -euo pipefail
[[ ${REX_AGENTS_LIVE:-} == 1 ]] || {
  echo "$(basename "$0") starts real agents and a real Rex session, and spends their tokens. Set REX_AGENTS_LIVE=1 to run it." >&2
  exit 2
}

here=$(cd "$(dirname "$0")" && pwd)
root=$(mktemp -d "${TMPDIR:-/tmp}/rex-agents-service.XXXXXX")
label="com.lapierrejl.rex-agents-e2e-$$"
bin="$root/bin"
installed=0

fail() { echo "FAIL [service]: $*" >&2; exit 1; }
# Remove the service first, and the directories only when that worked: a
# service left loaded must still find its unit file.
cleanup() {
  if ((installed)) && ! "$bin/rex-agents" service uninstall >/dev/null 2>&1; then
    echo "the service $label could not be uninstalled; left in place: $root" >&2
    case $(uname -s) in
      Darwin) launchctl print "gui/$(id -u)/$label" >&2 || true ;;
      Linux) systemctl --user status "${label##*.}.service" >&2 || true ;;
    esac
    return
  fi
  rm -rf "$root"
}
trap cleanup EXIT

mkdir -p "$bin" "$root/units" "$root/state"
(cd "$here/../.." && go build -o "$bin/rex-agents" ./cmd/rex-agents)
export PATH="$bin:$PATH"
printf 'version = 1\n' >"$root/config.toml"
export REX_AGENTS_CONFIG="$root/config.toml"
export REX_AGENTS_PATHS_STATE_DIR="$root/state"
export REX_AGENTS_SERVICE_LABEL="$label"
export REX_AGENTS_SERVICE_UNIT_DIR="$root/units"

# main_pid prints the service's process id, or nothing.
main_pid() {
  case $(uname -s) in
    Darwin) launchctl print "gui/$(id -u)/$label" 2>/dev/null | awk '$1 == "pid" && $2 == "=" {print $3}' ;;
    Linux) systemctl --user show -p MainPID --value "${label##*.}.service" | grep -v '^0$' || true ;;
  esac
}

wait_pid() { # $1 = a pid that must not be the answer
  local pid
  for _ in $(seq 1 60); do
    pid=$(main_pid)
    if [[ -n $pid && $pid != "${1:-}" ]]; then echo "$pid"; return 0; fi
    sleep 0.5
  done
  return 1
}

echo "== not installed yet"
if rex-agents service status >/dev/null 2>&1; then fail "status succeeds before install"; fi

echo "== install"
installed=1
out=$(rex-agents service install)
echo "$out"
grep -q "(found on PATH)" <<<"$out" || fail "install did not take rex-agents from PATH"
unit=$(sed -n 's/^unit: //p' <<<"$out")
rex_bin=$(sed -n 's/^rex: //p' <<<"$out")
[[ $rex_bin == /* ]] || fail "rex.binary is not absolute: $rex_bin"
grep -q "$rex_bin" "$unit" || fail "unit does not carry the absolute rex path"
rex-agents service status
sleep 3
[[ -z $(main_pid) ]] || fail "install started the watcher"

echo "== start"
rex-agents service start
pid=$(wait_pid "") || fail "the service never started"
rex-agents service start
[[ $(main_pid) == "$pid" ]] || fail "start on a running watcher replaced it"

echo "== install again changes nothing"
rex-agents service install >/dev/null
[[ $(main_pid) == "$pid" ]] || fail "a second install restarted the watcher"

echo "== a changed setting is picked up by installing again"
REX_AGENTS_TIMING_REST=2s rex-agents service install >/dev/null
grep -q "REX_AGENTS_TIMING_REST" "$unit" || fail "the changed setting is not in the unit"
changed=$(wait_pid "$pid") || fail "the running watcher was not restarted for the changed unit"
pid=$changed

echo "== service restart replaces the watcher"
REX_AGENTS_TIMING_REST=2s rex-agents service restart >/dev/null
restarted=$(wait_pid "$pid") || fail "service restart did not replace the watcher"
pid=$restarted

echo "== killed watcher comes back"
kill -9 "$pid"
new=$(wait_pid "$pid") || fail "the service manager did not restart the watcher"
echo "restarted: $pid -> $new"

echo "== stop leaves it installed, and nothing brings it back"
rex-agents service stop
sleep 3
[[ -z $(main_pid) ]] || fail "the watcher is still running after stop"
[[ -e $unit ]] || fail "stop removed the unit"
rex-agents service status
rex-agents service restart
REX_AGENTS_TIMING_REST=3s rex-agents service install >/dev/null
sleep 3
[[ -z $(main_pid) ]] || fail "restart or install started a stopped watcher"

echo "== start after stop"
rex-agents service start
wait_pid "" >/dev/null || fail "start after stop did not start the watcher"

echo "== uninstall leaves nothing"
rex-agents service uninstall
[[ ! -e $unit ]] || fail "unit file remains: $unit"
[[ -z $(main_pid) ]] || fail "the service is still loaded"
if rex-agents service status >/dev/null 2>&1; then fail "status succeeds after uninstall"; fi
echo "PASS [service]"
