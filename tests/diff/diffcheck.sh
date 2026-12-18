#!/usr/bin/env bash
# diffcheck.sh BASE HEAD: build rex-agents from two git refs, run the same
# cases against each with stub rex, systemctl and launchctl, and diff what
# they printed, how they exited, the state they wrote and what they asked the
# stubs. Exits 0 when the runs match, 1 with the diff when they do not, 2 when
# setup fails.
set -euo pipefail

die() {
	printf 'diffcheck: %s\n' "$*" >&2
	exit 2
}

[[ $# -eq 2 ]] || die "usage: diffcheck.sh BASE HEAD (two git refs)"
for tool in git go tar jq diff; do
	command -v "$tool" >/dev/null || die "$tool is not on PATH"
done

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo=$(git -C "$here" rev-parse --show-toplevel) || die "$here is not in a git checkout"
stubs=$here/stub

# A case that runs longer than this is killed and recorded as killed.
case_timeout=60

env -i DIFFCHECK_LOG=/dev/null DIFFCHECK_REPO="$repo" "$stubs/rex" whoami --json >/dev/null ||
	die "the stub rex cannot answer; it needs bash in /bin and jq in /usr/bin, /bin, /usr/local/bin or /opt/homebrew/bin"

commit() {
	git -C "$repo" rev-parse --verify --quiet "$1^{commit}" || die "$1 is not a commit"
}
base_commit=$(commit "$1")
head_commit=$(commit "$2")
if [[ " $base_commit $head_commit " == *" $(git -C "$repo" rev-parse HEAD) "* ]] &&
	[[ -n $(git -C "$repo" status --porcelain -- . ':(exclude)tests/diff') ]]; then
	echo "diffcheck: warning: the checkout has uncommitted changes; they are not built, only the commits are" >&2
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/rex-agents-diffcheck.XXXXXX") || die "cannot make a temp dir"
trap 'rm -rf "$work"' EXIT

# Panes of window_ls.json, which the stub rex answers for.
claude=block:01a25247-d7fe-7772-aa79-0f650245ed50 # label tkt-3, on a trust dialog
omp=block:01a25247-4dbf-7952-8392-fe1dc6a4e56d    # label shell, idle; -p cases run in it
asking=block:01a25247-197e-7d32-b8b1-da25fe9d4971 # label shell, on a permission prompt

build() {
	local commit=$1 side=$2 src=$work/src-$2
	mkdir -p "$src" "$work/bin/$side"
	git -C "$repo" archive "$commit" | tar -xf - -C "$src" || die "cannot extract $commit"
	(cd "$src" && go build -o "$work/bin/$side/rex-agents" ./cmd/rex-agents) || die "cannot build $commit"
}

# Every case runs in one environment at one path, and the binary under test
# is linked to one path, so the paths a command prints or writes (a service
# unit names its own binary) are the same for both builds.
env_dir=$work/env
run_bin=$work/run/rex-agents

fresh_env() {
	rm -rf "$env_dir"
	mkdir -p "$env_dir"/{home,config,state,runtime}
	chmod 700 "$env_dir/runtime"
	{
		if [[ $1 == named ]]; then
			printf '[host]\nname = "here"\n\n'
		fi
		# A JSON string is a valid TOML basic string.
		printf '[rex]\nbinary = %s\n\n' "$(jq -n --arg p "$stubs/rex" '$p')"
		printf '[remote]\nwait_slice = "1s"\n\n'
		printf '[hosts.box]\nserver = "box-server"\nprogram = ["rex-agents"]\n\n'
		printf '[hosts.fresh]\nserver = "fresh-server"\nprogram = ["rex-agents"]\n\n'
		printf '[hosts.down]\nserver = "down-server"\nprogram = ["rex-agents"]\n'
	} >"$env_dir/rex-agents.toml"
}

# scrub replaces what differs between runs and between machines: the digits
# of each RFC 3339 time, keeping its shape (whether it has a fraction, how its
# zone is written), and the random 32-hex-digit message ids.
scrub() {
	sed -E \
		-e 's/[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}/<date>T<time>/g' \
		-e 's/<time>\.[0-9]+/<time>.<frac>/g' \
		-e 's/(<time>(\.<frac>)?)[+-][0-9]{2}:[0-9]{2}/\1<zone>/g' \
		-e 's/(^|[^0-9a-f])[0-9a-f]{32}([^0-9a-f]|$)/\1<msgid>\2/g'
}

# snapshot_state copies the state dir into the case's record, scrubbed, with
# message ids and times in file names replaced as in the files.
snapshot_state() {
	local from=$env_dir/state to=$1 f rel
	[[ -d $from ]] || return 0
	while IFS= read -r f; do
		rel=$(printf '%s' "${f#"$from"/}" | scrub)
		if [[ -d $f ]]; then
			mkdir -p "$to/$rel"
		else
			mkdir -p "$(dirname "$to/$rel")"
			scrub <"$f" >"$to/$rel"
		fi
	done < <(find "$from" -mindepth 1 | LC_ALL=C sort)
}

# run [-p | -b BLOCK] [-k] [-u] [-s] [-o] [-a] [-B] [-i STDIN] [-e VAR=VALUE]... [-r REPLY]... [-c TOML] [-v SCREEN]... NAME ARGV...
#   -p        run inside the omp pane; -b BLOCK inside BLOCK
#   -k        keep the state the case before it left
#   -u        leave host.name unset
#   -s        the case polls, so how often depends on timing: record each
#             distinct stub call once, in the order first made, marked 1 or
#             many by how often it was made
#   -o        the case makes calls at once, so their order depends on timing:
#             record the calls sorted
#   -a        replace ages (queue ls's AGE, outbox ls's HELD, a message's
#             "0s ago"), which tick if a second passes between cases
#   -B        run the base build whichever side this is, so a case can read
#             what the other build wrote
#   -i STDIN  the case's stdin
#   -e VAR=VALUE  an environment variable for the case
#   -r REPLY  a reply of the other machine: a JSON object of exit, stdout and
#             stderr; repeat for later calls, the last one repeating
#   -c TOML   lines added to the case's config
#   -v SCREEN a recorded screen, by its path in the repo, for every pane's
#             captures; repeat for later captures, the last one repeating
run() {
	local block="" keep=0 host=named polls=0 sorted=0 ages=0 bin=$side_bin stdin="" replies=() extra=() toml="" screens=() opt
	OPTIND=1
	while getopts pb:kusoaBi:e:r:c:v: opt; do
		case $opt in
		p) block=$omp ;;
		b) block=$OPTARG ;;
		k) keep=1 ;;
		u) host=unnamed ;;
		s) polls=1 ;;
		o) sorted=1 ;;
		a) ages=1 ;;
		B) bin=$work/bin/base/rex-agents ;;
		i) stdin=$OPTARG ;;
		e) extra+=("$OPTARG") ;;
		r) replies+=("$OPTARG") ;;
		c) toml=$OPTARG ;;
		v) screens+=("$OPTARG") ;;
		*) die "run: bad option" ;;
		esac
	done
	shift $((OPTIND - 1))
	local name=$1
	shift
	local dir=$out/$name
	[[ ! -e $dir ]] || die "two cases are named $name"
	mkdir -p "$dir"
	if [[ $keep == 0 ]]; then
		fresh_env "$host"
	fi
	if [[ -n $toml ]]; then
		printf '\n%s\n' "$toml" >>"$env_dir/rex-agents.toml"
	fi
	rm -rf "$env_dir/stub" "$env_dir/replies" "$env_dir/screens"
	mkdir -p "$env_dir/stub"
	if [[ ${#replies[@]} -gt 0 ]]; then
		printf '%s\n' "${replies[@]}" >"$env_dir/replies"
	fi
	if [[ ${#screens[@]} -gt 0 ]]; then
		printf '%s\n' "${screens[@]}" >"$env_dir/screens"
	fi
	ln -f "$bin" "$run_bin"
	local envs=(
		HOME="$env_dir/home"
		XDG_CONFIG_HOME="$env_dir/config"
		XDG_STATE_HOME="$env_dir/state"
		XDG_RUNTIME_DIR="$env_dir/runtime"
		REX_AGENTS_CONFIG="$env_dir/rex-agents.toml"
		PATH="$stubs"
		DIFFCHECK_LOG="$dir/calls"
		DIFFCHECK_REPO="$repo"
		DIFFCHECK_SCRATCH="$env_dir/stub"
		DIFFCHECK_REPLIES="$env_dir/replies"
		DIFFCHECK_SCREENS="$env_dir/screens"
		${extra[@]+"${extra[@]}"}
	)
	if [[ -n $block ]]; then
		envs+=(REX_BLOCK="$block")
	fi
	printf '%q ' "$@" >"$dir/argv"
	local status=0 pid dog
	printf '%s' "$stdin" | env -i "${envs[@]}" "$run_bin" "$@" >"$dir/stdout.raw" 2>"$dir/stderr.raw" &
	pid=$!
	# A watchdog in place of timeout(1), which stock macOS lacks.
	(
		trap 'kill "$s" 2>/dev/null; exit 0' TERM
		sleep "$case_timeout" &
		s=$!
		wait "$s"
		kill -TERM "$pid" 2>/dev/null && echo "killed after ${case_timeout}s" >"$dir/killed"
	) &
	dog=$!
	wait "$pid" || status=$?
	kill -TERM "$dog" 2>/dev/null || true
	wait "$dog" 2>/dev/null || true
	echo "$status" >"$dir/status"
	scrub <"$dir/stdout.raw" >"$dir/stdout"
	scrub <"$dir/stderr.raw" >"$dir/stderr"
	rm "$dir/stdout.raw" "$dir/stderr.raw"
	if [[ $ages == 1 ]]; then
		sed -E 's/(^| )[0-9]+[smhd]( |$)/\1<age>\2/g' "$dir/stdout" >"$dir/stdout.ages"
		mv "$dir/stdout.ages" "$dir/stdout"
	fi
	if [[ -e $dir/calls ]]; then
		scrub <"$dir/calls" >"$dir/calls.scrubbed"
		if [[ $polls == 1 ]]; then
			awk '{ if (!($0 in n)) order[k++] = $0; n[$0]++ }
				END { for (i = 0; i < k; i++) print (n[order[i]] > 1 ? "many" : "1"), order[i] }' \
				"$dir/calls.scrubbed" >"$dir/calls"
			rm "$dir/calls.scrubbed"
		elif [[ $sorted == 1 ]]; then
			LC_ALL=C sort "$dir/calls.scrubbed" >"$dir/calls"
			rm "$dir/calls.scrubbed"
		else
			mv "$dir/calls.scrubbed" "$dir/calls"
		fi
	fi
	snapshot_state "$dir/state"
}

# walk ARGV...: --help for a command and every command under it, and for each
# that takes -w, an unknown flag and a missing -w. Subcommands are read from
# each help's "Available Commands"; see the README for why not __complete.
walk() {
	local name
	name=help-$(IFS=-; echo "${*:-root}")
	run "$name" "$@" --help
	if grep -q -- '-w, --window' "$out/$name/stdout"; then
		run "${name#help-}-unknown-flag" "$@" --no-such-flag
		run "${name#help-}-no-w" "$@"
	fi
	local sub
	while IFS= read -r sub; do
		walk "$@" "$sub"
	done < <(sed -n '/^Available Commands:/,/^$/{/^  /s/^  \([^ ]*\).*/\1/p;}' "$out/$name/stdout")
}

reply() {
	jq -cn --argjson exit "$1" --arg stdout "$2" --arg stderr "$3" '{exit: $exit, stdout: $stdout, stderr: $stderr}'
}

cases() {
	walk
	run version --version

	run config-show config show
	run config-show-defaults config show --defaults
	run -o doctor doctor
	run -o doctor-json doctor --json
	run -o -e SSH_AUTH_SOCK=/nonexistent/agent.sock doctor-ssh-agent doctor

	# Reading panes.
	run list-agents list-agents
	run list-agents-json list-agents --json
	run capture-pane capture-pane -w tkt-3
	run peek-input peek-input -w "$omp"
	run peek-prompt peek-prompt -w tkt-3
	run peek-prompt-json peek-prompt --json -w tkt-3

	# Answering a permission prompt.
	run peek-permission peek-prompt -w "$asking"
	run peek-permission-json peek-prompt --json -w "$asking"
	local prompt
	prompt=$(jq -r '.prompt.id // "none"' "$out/peek-permission-json/stdout" 2>/dev/null) || prompt=none
	run respond-option respond -w "$asking" --prompt "$prompt" 1
	run respond-option-json respond --json -w "$asking" --prompt "$prompt" 1
	run respond-no-such-option respond -w "$asking" --prompt "$prompt" 99
	run respond-stale-prompt respond -w "$asking" --prompt no-such-prompt 1
	run respond-no-prompt respond -w tkt-3 --prompt no-such-prompt 1
	run respond-not-waiting respond -w "$omp" --prompt "$prompt" 1
	run respond-not-a-number respond -w "$asking" --prompt "$prompt" one
	run -c $'[agents.claude]\napp = "not-claude"' \
		respond-no-adapter respond -w "$asking" --prompt "$prompt" 1
	run -v internal/agent/testdata/claude_permission.vt -v internal/agent/testdata/claude_permission2.vt \
		respond-prompt-changed respond -w "$asking" --prompt "$prompt" 1
	run peek-not-waiting peek-prompt -w "$omp"
	run peek-not-waiting-json peek-prompt --json -w "$omp"

	# Waits.
	run wait-state wait-for agent-state -w tkt-3 --until blocked --timeout 1000
	run wait-state-json wait-for agent-state --json -w tkt-3 --until blocked --timeout 1000
	run -s wait-state-timeout wait-for agent-state -w tkt-3 --until idle --timeout 1000
	run -s wait-state-unknown-state wait-for agent-state -w tkt-3 --until no-such-state --timeout 1000
	run wait-state-negative-timeout wait-for agent-state -w tkt-3 --until idle --timeout -1
	run wait-entry-unknown wait-for entry --timeout 1 no-such-entry

	# The queue.
	run queue queue -w tkt-3 "some text"
	run -k -a queue-ls queue ls
	run -k queue-ls-json queue ls --json
	local id
	id=$(jq -r '.entries[0].id' "$out/queue-ls-json/stdout" 2>/dev/null) || id=no-entry
	run -k -s wait-entry-timeout wait-for entry --timeout 1000 "$id"
	run -k -s wait-entry-timeout-json wait-for entry --json --timeout 1000 "$id"
	run -k queue-rm queue rm "$id"
	run -k -a queue-ls-after-rm queue ls
	run -s queue-wait-timeout queue --wait -w tkt-3 --timeout 1000 "some text"
	run -s queue-wait-until-timeout queue --wait --json -w tkt-3 --until idle --timeout 1000 "some text"

	# Mail, and the hook that tells a pane about it.
	run -b "$claude" -i '{}' hook-no-mail hook claude UserPromptSubmit
	run -k -p send-in-pane send-agent-message -w tkt-3 --subject hello "a body"
	run -k -b "$claude" -i '{}' hook-mail hook claude UserPromptSubmit
	run -k -b "$claude" -i '{}' hook-mail-again hook claude UserPromptSubmit
	run -k -b "$claude" -i '{}' hook-turn-end hook claude Stop
	run -k -a -b "$claude" read-in-pane read-agent-messages --unread
	run -k -b "$claude" read-in-pane-again read-agent-messages --unread
	run -p send-for-json send-agent-message -w tkt-3 --subject hello "a body"
	run -k -b "$claude" read-in-pane-json read-agent-messages --unread --json
	run -p send-by-suffix send-agent-message -w 0245ed50 --subject hello "a body"
	run -p send-by-id send-agent-message -w "$claude" --subject hello "a body"
	run send-outside-pane send-agent-message -w tkt-3 --subject hello "a body"
	run read-outside-pane read-agent-messages --unread
	run outbox-ls outbox ls
	run -p held-for-down send-agent-message -w tkt-3@down --subject hello "a body"
	run -k -a outbox-ls-held outbox ls

	# State written by the base build and read by the head build, and the
	# reverse. On the base side both are the base build.
	run -B -p cross-base-queues queue -w tkt-3 "some text"
	run -k -a cross-head-lists-queue queue ls
	run -B -p cross-base-sends send-agent-message -w tkt-3 --subject hello "a body"
	run -k -a -b "$claude" cross-head-reads-mail read-agent-messages --unread
	run -B -p cross-base-holds send-agent-message -w tkt-3@down --subject hello "a body"
	run -k -a cross-head-lists-outbox outbox ls
	run -p cross-head-queues queue -w tkt-3 "some text"
	run -k -B -a cross-base-lists-queue queue ls
	run -p cross-head-sends send-agent-message -w tkt-3 --subject hello "a body"
	run -k -B -a -b "$claude" cross-base-reads-mail read-agent-messages --unread
	run -p cross-head-holds send-agent-message -w tkt-3@down --subject hello "a body"
	run -k -B -a cross-base-lists-outbox outbox ls

	# Closing panes.
	run close-window close-window -w "$claude"
	run close-window-label close-window -w tkt-3
	run close-window-suffix close-window -w 0245ed50
	run close-window-box close-window -w tkt-3@box

	# start-agent, as far as the stub's pane reaches ready.
	run -p start-agent start-agent omp --name worker --cwd /
	run -p start-agent-json start-agent omp --json --name worker --cwd /
	run start-agent-outside-pane start-agent omp --name worker --cwd /
	run start-agent-unknown-flag start-agent --no-such-flag

	# start-agent on box lending this machine's SSH agent: a tab in this session.
	local started='{"outcome":"ready","pane":"block:stub-started","session":"S","name":"worker","harness":"omp","tab":"agents","argv":["omp"]}'
	run -p -r "$(reply 0 "$started" "")" \
		start-agent-forward-flag start-agent omp --name worker --cwd / --session S --host box --forward-ssh-agent
	run -p -e REX_AGENTS_SSH_AGENT_HOSTS=box -r "$(reply 0 "$started" "")" \
		start-agent-forward-listed start-agent omp --name worker --cwd / --session S --host box
	run -p -e REX_AGENTS_SSH_AGENT_HOSTS=box \
		start-agent-forward-listed-false start-agent omp --name worker --cwd / --session S --host box --forward-ssh-agent=false
	run start-agent-forward-no-host start-agent omp --name worker --cwd / --forward-ssh-agent

	# The service, against the stub systemctl.
	run service-status service status
	run -k service-install service install
	run -k service-status-installed service status
	run -k service-start service start
	run -k -p service-queue-installed queue -w tkt-3 "some text"
	run -k service-uninstall service uninstall

	# Hosts.
	run -p unknown-host send-agent-message -w tkt-3@nohost --subject hello "a body"
	run -u host-without-name list-agents --host box
	run list-agents-box list-agents --host box
	run list-agents-fresh list-agents --host fresh
	run list-agents-down list-agents --host down

	# Lending this machine's SSH agent; the stub's forward ends at once.
	# walk covers its help, a bad flag and no --host.
	run forward-ssh-agent-box forward-ssh-agent --host box --agent /tmp/agent.sock
	run forward-ssh-agent-unknown-host forward-ssh-agent --host nohost
	run forward-ssh-agent-box-pane forward-ssh-agent --host box -w tkt-3

	# Forwarded commands, with the other machine's reply chosen per case.
	run forwarded-wait wait-for agent-state -w tkt-3@box --until idle --timeout 1000
	run -r "$(reply 1 "" $'rex-agents: no such pane: "tkt-3"\n')" \
		forwarded-wait-fails wait-for agent-state -w tkt-3@box --until idle --timeout 1000
	run -r "$(reply 2 "" $'rex-agents: timed out; the pane is blocked\n')" -r "$(reply 0 $'idle\n' "")" \
		forwarded-wait-resliced wait-for agent-state -w tkt-3@box --until idle --timeout 2500
	run -r "$(reply 2 "" $'rex-agents: timed out; the pane is blocked\n')" \
		forwarded-wait-times-out wait-for agent-state -w tkt-3@box --until idle --timeout 2500
	run forwarded-wait-negative wait-for agent-state -w tkt-3@box --until idle --timeout -1
	run -r "$(reply 1 "" $'rex-agents: unknown flag: --timeout\n')" \
		forwarded-entry-too-old wait-for entry --host box --timeout 1000 q-stub
	run forwarded-queue-wait queue --wait -w tkt-3@box "some text"
	run forwarded-queue-wait-json queue --wait --json -w tkt-3@box "some text"
	run -r "$(reply 1 "" $'rex-agents: unknown flag: --json\n')" \
		forwarded-queue-too-old queue --wait -w tkt-3@box "some text"
	run -r "$(reply 1 "" $'rex-agents: no such pane: "tkt-3"\n')" \
		forwarded-queue-refused queue --wait -w tkt-3@box "some text"
	run -r "$(reply 0 $'not json\n' "")" \
		forwarded-queue-bad-reply queue --wait -w tkt-3@box "some text"
	run -r "$(reply 0 '{"id":"q-stub","pane":"tkt-3"}' "")" -r "$(reply 1 "" $'rex-agents: unknown flag: --timeout\n')" \
		forwarded-queue-entry-too-old queue --wait -w tkt-3@box "some text"
	run forwarded-wait-down wait-for agent-state -w tkt-3@down --until idle --timeout 1000
	run host-reserved list-agents --host local
	run -p forwarded-send send-agent-message -w tkt-3@box --subject hello "a body"
	run -p -r "$(reply 1 "" $'rex-agents: no such pane: "tkt-3"\n')" \
		forwarded-send-fails send-agent-message -w tkt-3@box --subject hello "a body"

	# receive, refused and run.
	run receive-no-from-host receive -- list-agents
	run -u receive-no-host-name receive --from-host box -- list-agents
	run receive-own-host receive --from-host HERE -- list-agents
	run receive-unknown-host receive --from-host nohost -- list-agents
	run receive-not-forwardable receive --from-host box -- read-agent-messages --unread
	run receive-list-agents receive --from-host box -- list-agents --json=true
	run receive-queue receive --from-host box -- queue --json=true --window=tkt-3 -- "some text"
	run receive-wait receive --from-host box -- wait-for agent-state --timeout=1000 --until=blocked --window=tkt-3
	run receive-send receive --from-host box --from-pane block:remote --from-label sender \
		--message-id 0123456789abcdef0123456789abcdef -- send-agent-message --subject=hello --window=tkt-3 "a body"
	run receive-fails receive --from-host box -- capture-pane --window=no-such-pane
}

build "$base_commit" base
build "$head_commit" head
mkdir -p "$(dirname "$run_bin")"
for side in base head; do
	out=$work/out/$side
	side_bin=$work/bin/$side/rex-agents
	mkdir -p "$out"
	cases
done

cd "$work/out"
status=0
diff -r base head || status=$?
case $status in
0) echo "diffcheck: $1 and $2 match on $(find base -mindepth 1 -maxdepth 1 | wc -l | tr -d ' ') cases" ;;
1) exit 1 ;;
*) die "diff failed" ;;
esac
