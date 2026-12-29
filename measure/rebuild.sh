#!/bin/sh
# Rebuilds the search index of the running stack that Compose's own
# variables name (COMPOSE_FILE, COMPOSE_ENV_FILES), and prints the record of
# it, a Markdown file for measure/records: how long it took, what memory it
# left and took, and what was killed. Progress goes to standard error.
# It fails when the rebuild failed or anything was killed, and the record then
# says why. There is no record when no rebuild was queued, when a container of
# the stack was removed or made anew meanwhile, when a service the script must
# ask afterwards does not answer for five minutes, or when Meilisearch has more
# writes than the script asks it for.
# README.md says what must stand first. Needs jq. Example:
#   measure/rebuild.sh "Rebuild of an empty index at the laptop size" > measure/records/2027-01-10-rebuild-empty-laptop.md
set -eu
if [ $# -ne 1 ]; then
	echo 'usage: rebuild.sh "TITLE"' >&2
	exit 64
fi
title=$1

folder=$(dirname "$0")
# shellcheck source=measure/stack.sh
. "$folder/stack.sh"
stop() {
	echo "rebuild.sh: $1" >&2
	exit 1
}
# again COMMAND ... prints what COMMAND prints, and asks again for up to five
# minutes while it fails: after a kill, Docker may still be starting
# Meilisearch, or PostgreSQL recovering, which can take over a minute on a
# slow disk. A function given to it joins its commands with &&, since set -e
# does not hold in it.
again() {
	tries=60
	until answer=$("$@"); do
		tries=$((tries - 1))
		[ "$tries" -gt 0 ] || return 1
		sleep 5
	done
	printf '%s\n' "$answer"
}
# writes SINCE prints Meilisearch's tasks that write or delete documents, of
# those sent after SINCE.
writes() {
	meilisearch "/tasks?limit=10000&types=documentAdditionOrUpdate,documentDeletion&afterEnqueuedAt=$1"
}
# casualties prints how often Docker restarted the service of each of
# $containers, whether it is stopped, 1 or 0, and how many of PostgreSQL's
# processes Linux killed for lack of memory. A service whose only process is
# killed restarts, or stays stopped when its Compose file does not have it
# restart, but PostgreSQL goes on without one of its own:
# https://docs.kernel.org/admin-guide/cgroup-v2.html, "memory.events".
# shellcheck disable=SC2086 # One container a word: an ID has no space.
casualties() {
	docker inspect --format '{{$service := index .Config.Labels "com.docker.compose.service"}}{{$service}} restarted: {{.RestartCount}}
{{$service}} stopped: {{if .State.Running}}0{{else}}1{{end}}' $containers &&
		docker compose exec -T postgres awk '/^oom_kill /{print "postgres processes killed: " $2; found = 1} END {exit !found}' \
			/sys/fs/cgroup/memory.events </dev/null
}
# sample TIMES prints, once a second, the MB of memory the machine has
# available, and those Meilisearch holds itself (anon), without the files the
# system keeps in memory for it. /proc/meminfo in a container is the whole
# machine's.
sample() {
	# shellcheck disable=SC2016 # awk's fields, and the container's shell.
	in_meilisearch 'for n in $(seq '"$1"'); do
		sleep 1
		awk "/^MemAvailable:/{available = \$2 * 1024 / 1e6}
			/^anon / && available {printf \"%d %d\\n\", available, \$2 / 1e6; found = 1}
			END {exit !found}" /proc/meminfo /sys/fs/cgroup/memory.stat
	done'
}

# 1. The head, which also refuses a stack that was not seeded whole. Before
# the rebuild, so what it says of the machine is not the rebuild's own.
head=$("$folder/record-head.sh" "$title")

# 2. An index nobody writes to: another job's writes would be measured too.
index=$(ask index.sql -infinity '[]')
writing=$(printf '%s' "$index" | jq -r .writing)
[ "$writing" = 0 ] || stop "$writing jobs still write to the search index, e.g. an earlier run's or a rebuild's: wait until none does"

# 3. What stands before the rebuild. Each is read once here, so a machine
# that cannot tell one stops the script before the rebuild, not after it.
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# Else the sampler below would go on after a script that was stopped.
trap 'exit 130' HUP INT TERM
# The same containers are asked about afterwards, since one that stopped is no
# longer listed. --all would list it, but also what docker compose run left
# behind, which has the name of its service too:
# https://docs.docker.com/reference/cli/docker/compose/ps/
containers=$(docker compose ps -q)
casualties >"$work/before"
disk_before=$(index_size)
sample 1 >"$work/memory"
clock=$(ask rebuild.sql infinity)
started=$(printf '%s' "$clock" | jq -r .now)

# 4. The rebuild, with the memory read beside it. The outer loop goes on
# after a Meilisearch that was killed. The inner one is short, since what
# runs in the container outlives a killed docker compose exec.
while :; do
	sample 20 2>/dev/null || sleep 1
done >>"$work/memory" &
sampler=$!
trap 'kill "$sampler" 2>/dev/null || true; rm -rf "$work"' EXIT
echo "rebuild.sh: the rebuild runs" >&2
code=0
# Without Docker's own warnings: the record is public, and one can hold a part
# of a secret, e.g. of a password with a $ in it.
docker --log-level error compose exec -T amplop amplop rebuild-search </dev/null >"$work/output" 2>&1 || code=$?
printed=$(cat "$work/output")

# 5. The run itself, and not the command, says how the rebuild ended and when:
# the command stops waiting after a while (rebuildSearchTimeout in
# backend/cmd/amplop/search.go), and ends when amplop is killed, while the
# rebuild goes on.
value() { printf '%s' "$run" | jq -r "$1"; }
waited=
while :; do
	run=$(again ask rebuild.sql "$started") || stop "the database does not say how the rebuild went, so there is no record"
	running=$(value 'if .run then .run.running else "none" end')
	case $running in
	true) ;;
	none)
		stop "rebuild-search ended with exit code $code and queued no rebuild, so there is no record. It printed:
$printed"
		;;
	*) break ;;
	esac
	if [ -z "$waited" ]; then
		echo "rebuild.sh: rebuild-search ended with exit code $code, and the rebuild goes on: waiting for it" >&2
		waited=1
	fi
	sleep 5
done
kill "$sampler"
# Its number may be another program's from now on.
trap 'rm -rf "$work"' EXIT
# Before anything else is asked: the last readings in the container go on for
# some seconds, and are not of the rebuild.
memory=$(awk '
	NR == 1 || $1 < least {least = $1}
	$2 > most {most = $2}
	END {printf "%d MB available on the machine at the least, %d MB held by Meilisearch at the most, read %d times", least, most, NR}' "$work/memory")
ended=$(value .run.status)
seconds=$(value .run.seconds)
beside=$(value '.run.beside // "none"')

# 6. What it did to the stack.
again casualties >"$work/after" || stop "Docker does not say what was killed, so there is no record"
lost=$(awk -F ': ' '
	NR == FNR {before[$1] = $2; next}
	$2 > before[$1] {printf "%s%s: %d", comma, $1, $2 - before[$1]; comma = ", "}' "$work/before" "$work/after")
# 128 and the number of SIGKILL. It runs in amplop's container, which goes on
# without it.
if [ "$code" -eq 137 ]; then
	lost="${lost:+$lost, }rebuild-search killed: 1"
fi
tasks=$(again writes "$started") || stop "Meilisearch does not list its writes, so there is no record"
# A write that still waits counts with its wait so far.
sent=$(printf '%s' "$tasks" | jq -r --argjson run "$run" '
	def at: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
	if .total > (.results | length) then error("Meilisearch lists only some of its \(.total) writes") else .results end
	| if length == 0 then "none" else
		"\(length), the longest \(map((.finishedAt // $run.now | at) - (.enqueuedAt | at)) | max) s from sent to applied, and " +
		"\(map(select(.finishedAt == null)) | length) still waited at the end" end')
disk_after=$(again index_size) || stop "Meilisearch's container does not say how large the index is, so there is no record"

# 7. The record.
failed=
if [ "$ended" != SUCCESS ]; then
	failed="the rebuild ended as $ended"
fi
if [ -n "$lost" ]; then
	failed="${failed:+$failed; }killed or restarted: $lost"
fi
printf '%s\n\n' "$head"
if [ -n "$failed" ]; then
	printf '**Failed: %s.**\n\n' "$failed"
else
	printf '**Passed.**\n\n'
fi
cat <<EOT
## The rebuild

| | |
|---|---|
| Started | $started |
| Time, from queued to ended | $((seconds / 60)) minutes $((seconds % 60)) seconds |
| Memory | $memory |
| Killed or restarted | ${lost:-none} |
| Writes to Meilisearch | $sent |
| Search index on the disk | $disk_before before, $disk_after after |
| Other jobs that wrote to the index | $beside |

What \`rebuild-search\` printed:

\`\`\`text
$printed
\`\`\`
EOT
if [ -n "$failed" ]; then
	stop "failed: $failed"
fi
