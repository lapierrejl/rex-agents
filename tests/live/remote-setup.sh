#!/usr/bin/env bash
# Prepares this machine for one remote.sh run: builds rex-agents from the tree
# this script sits in into <root>/RUN_ID, with a throwaway config and state dir,
# and a wrapper that sets them. remote.sh runs it on both machines, on the other
# one through rex run, where no variable from the caller arrives: the wrapper,
# not the environment, is what keeps the person's own config and store out.
#
# Usage: remote-setup.sh RUN_ID SELF PEER PEER_SERVER PEER_PROGRAM [GO [CLAUDE]]
#   SELF          this machine's host.name for the run
#   PEER          the other machine's host.name
#   PEER_SERVER   what rex -S takes for the other machine's Rex server
#   PEER_PROGRAM  the other machine's wrapper, its hosts.PEER.program
#   GO            absolute path of the go to build with; empty = go on PATH
#   CLAUDE        absolute path of claude, written as agents.claude.command into
#                 the run's config; empty = the default, claude on the pane's PATH
# Prints REX_AGENTS_E2E_RUN_DIR=<dir> and REX_AGENTS_E2E_WRAPPER=<path> last.
set -euo pipefail
(($# >= 5 && $# <= 7)) || { echo "usage: remote-setup.sh RUN_ID SELF PEER PEER_SERVER PEER_PROGRAM [GO [CLAUDE]]" >&2; exit 2; }
run_id=$1 self=$2 peer=$3 peer_server=$4 peer_program=$5 go=${6:-} claude=${7:-}

[[ $run_id =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { echo "RUN_ID '$run_id': a letter or digit, then letters, digits, '.', '_' and '-'" >&2; exit 2; }
for n in "$self" "$peer"; do
  [[ $n =~ ^[A-Za-z0-9._-]{1,24}$ && $n != local ]] || { echo "host name '$n': 1 to 24 of [A-Za-z0-9._-], not 'local'" >&2; exit 2; }
done
[[ $self != "$peer" ]] || { echo "SELF and PEER are both '$self'" >&2; exit 2; }
# These go into the TOML file as basic strings.
for v in "$peer_server" "$peer_program" ${claude:+"$claude"}; do
  [[ -n $v && $v != *[\"\\[:cntrl:]]* ]] || { echo "'$v': must be non-empty, with no quote, backslash or control character" >&2; exit 2; }
done
for v in ${go:+"$go"} ${claude:+"$claude"}; do
  [[ $v == /* && -f $v && -x $v ]] || { echo "'$v' is not an executable file given by its absolute path on this machine" >&2; exit 1; }
done
[[ -n $go ]] || go=$(command -v go) ||
  { echo "go is not on this machine's PATH ($PATH); rex run uses the login shell's PATH. Name it with GO." >&2; exit 1; }
command -v rex >/dev/null || { echo "rex is not on this machine's PATH ($PATH); rex run uses the login shell's PATH" >&2; exit 1; }

here=$(cd "$(dirname "$0")" && pwd)
src=$(cd "$here/../.." && pwd)
root=${REX_AGENTS_E2E_ROOT:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-agents-e2e}
run_dir="$root/$run_id"
# remote.sh makes the run dir itself; one already set up fails here.
mkdir -p "$run_dir"
mkdir "$run_dir/bin" "$run_dir/bin/real" "$run_dir/state" "$run_dir/work"
(cd "$src" && "$go" build -o "$run_dir/bin/real/rex-agents" ./cmd/rex-agents)

config="$run_dir/config.toml"
cat >"$config" <<TOML
version = 1

[host]
  name = "$self"

[remote]
  session = "$run_id-recv"

[hosts."$peer"]
  server = "$peer_server"
  program = ["$peer_program"]

[agents.claude.dialogs]
  trust = "accept"
TOML
if [[ -n $claude ]]; then
  printf '\n[agents.claude]\n  command = ["%s"]\n' "$claude" >>"$config"
fi

# The service label is one nothing installs, so a command that starts the
# watcher on demand never touches the person's own service. Every REX_AGENTS_*
# the login shell sets is dropped first: REX_AGENTS_HOST_NAME there would
# override the run's host.name with the machine's real one. The log line names
# the pane that ran the build, as setup.sh's shim does.
wrapper="$run_dir/bin/rex-agents"
cat >"$wrapper" <<'SH'
#!/usr/bin/env bash
d=$(cd "$(dirname "$0")/.." && pwd)
while IFS= read -r v; do unset "$v"; done < <(compgen -e | grep '^REX_AGENTS_')
export REX_AGENTS_CONFIG="$d/config.toml"
export REX_AGENTS_PATHS_STATE_DIR="$d/state"
export REX_AGENTS_SERVICE_LABEL="com.lapierrejl.rex-agents-e2e-${d##*/}"
printf '%s\t%s\n' "${REX_BLOCK:-}" "$*" >>"$d/invocations.log"
exec "$d/bin/real/rex-agents" "$@"
SH
chmod +x "$wrapper"
[[ $(REX_AGENTS_HOST_NAME=not-this-run "$wrapper" config show | awk '/^\[/ { t = $0 } t == "[host]" && $1 == "name" { print $3 }') == "\"$self\"" ]] ||
  { echo "the wrapper does not run as host.name $self" >&2; exit 1; }

echo "REX_AGENTS_E2E_RUN_DIR=$run_dir"
echo "REX_AGENTS_E2E_WRAPPER=$wrapper"
