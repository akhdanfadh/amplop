#!/usr/bin/env bats
# Tests what measure/rebuild.sh does with each thing it can find: which stacks
# it rebuilds nothing on, that it measures the rebuild and not the command
# that asked for it, what makes a rebuild fail, and what the record then
# says. A fake docker answers for the stack, and a fake record-head.sh for the
# head, which record-head.bats tests. The queries' answers are held by
# measure_test.go in backend/internal/mail/mailjobs, and a real rebuild is
# make check-measure's. Needs jq. make check-scripts runs it.

load ../scripts/on-failure

bats_require_minimum_version 1.5.0

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	# rebuild.sh and stack.sh beside a fake record-head.sh.
	FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$FAKE/bin"
	cp "$BATS_TEST_DIRNAME/rebuild.sh" "$BATS_TEST_DIRNAME/stack.sh" "$BATS_TEST_DIRNAME/index.sql" "$BATS_TEST_DIRNAME/rebuild.sql" "$FAKE"
	cat > "$FAKE/record-head.sh" <<-'EOF'
		#!/bin/sh
		[ ! -e "$FAKE/no-head" ] || { echo "the seeding was stopped" >&2; exit 1; }
		printf '# %s\n\nThe head.\n' "$1"
	EOF

	# docker answers from the file of what it is asked: index, run, restarts,
	# or writes; what it runs in a container is run here, on meminfo,
	# memory.stat, memory.events, or disk in place of the container's own. The
	# clock is always the same. A file fails-<what> holds how many times it
	# first fails to answer, with containers, clock, kills, and memory as names
	# too. The rebuild is the file during, which changes the others, and after
	# is what happens once it has ended.
	cat > "$FAKE/bin/docker" <<-'EOF'
		#!/bin/sh
		able() {
			left=$(cat "$FAKE/fails-$1" 2>/dev/null) || return 0
			[ "$left" -gt 0 ] || return 0
			echo $((left - 1)) > "$FAKE/fails-$1"
			echo "docker cannot tell: $1" >&2
			exit 1
		}
		# As Compose does for a $ in the settings file.
		if [ "$1 $2" = "--log-level error" ]; then
			shift 2
		elif [ "$2 $3 $4 $5" = "exec -T amplop amplop" ]; then
			echo 'level=warning msg="The \"ecretpart\" variable is not set. Defaulting to a blank string."' >&2
		fi
		case $* in
		"compose exec -T postgres psql -U amplop -d amplop -v ON_ERROR_STOP=1 -At")
			read -r parameters
			cat > "$FAKE/query"
			if cmp -s "$FAKE/query" "$FAKE/index.sql"; then
				able index
				printf '%s\n' "$parameters" > "$FAKE/index.parameters"
				cat "$FAKE/index"
			elif ! cmp -s "$FAKE/query" "$FAKE/rebuild.sql"; then
				echo "unexpected query" >&2
				exit 1
			elif [ "$parameters" = "\\bind 'infinity'" ]; then
				able clock
				echo '{"now": "2027-01-10T09:00:00.250Z", "run": null}'
			else
				able run
				printf '%s\n' "$parameters" > "$FAKE/run.parameters"
				# One answer a line, the last one again and again.
				head -n 1 "$FAKE/run"
				[ "$(wc -l < "$FAKE/run")" -eq 1 ] || { sed 1d "$FAKE/run" > "$FAKE/rest" && mv "$FAKE/rest" "$FAKE/run"; }
			fi
			;;
		"compose exec -T meilisearch sh -c "*)
			case $7 in
			*curl*) able writes ;;
			*MemAvailable*) able memory ;;
			esac
			command=$(printf '%s' "$7" | sed "s|/proc/meminfo|$FAKE/meminfo|; s|/sys/fs/cgroup/memory.stat|$FAKE/memory.stat|")
			MEILI_MASTER_KEY=the-key exec sh -c "$command"
			;;
		"compose exec -T meilisearch du -sk /meili_data") able disk; cat "$FAKE/disk" ;;
		"compose exec -T postgres awk "*" /sys/fs/cgroup/memory.events") able kills; exec awk "$6" "$FAKE/memory.events" ;;
		"compose ps -q")
			able containers
			awk '$1 !~ /-run$/ && $4 == 0 {print $1}' "$FAKE/restarts"
			;;
		"compose ps -aq") awk '{print $1}' "$FAKE/restarts" ;;
		"inspect --format $(cat "$FAKE/format") "*)
			able restarts
			[ ! -e "$FAKE/asked" ] || [ ! -e "$FAKE/after" ] || . "$FAKE/after"
			shift 3
			code=0
			for id; do
				awk -v id="$id" '$1 == id {print $2 " restarted: " $3 "\n" $2 " stopped: " $4; found = 1} END {exit !found}' "$FAKE/restarts" ||
					{ echo "error: no such object: $id" >&2; code=1; }
			done
			exit "$code"
			;;
		"compose exec -T amplop amplop rebuild-search") touch "$FAKE/asked"; . "$FAKE/during" ;;
		*) echo "unexpected: docker $*" >&2; exit 1 ;;
		esac
	EOF
	# curl answers as Meilisearch does, once a header it reads from standard
	# input has the key.
	cat > "$FAKE/bin/curl" <<-'EOF'
		#!/bin/sh
		printf '%s\n' "$*" > "$FAKE/curl"
		[ "$(cat)" = "Authorization: Bearer the-key" ] || exit 22
		cat "$FAKE/writes"
	EOF
	# Each container's restarts and whether it is stopped, by its service. No
	# other format has an answer:
	# https://docs.docker.com/reference/cli/docker/inspect/
	cat > "$FAKE/format" <<-'EOF'
		{{$service := index .Config.Labels "com.docker.compose.service"}}{{$service}} restarted: {{.RestartCount}}
		{{$service}} stopped: {{if .State.Running}}0{{else}}1{{end}}
	EOF
	# awk counts the readings of the memory that have ended.
	REAL_AWK=$(command -v awk)
	cat > "$FAKE/bin/awk" <<-'EOF'
		#!/bin/sh
		"$REAL_AWK" "$@"
		code=$?
		case $* in *"$FAKE/meminfo"*) echo read >> "$FAKE/readings" ;; esac
		exit "$code"
	EOF
	# The script's folder for its own files. macOS's own mktemp ignores TMPDIR.
	cat > "$FAKE/bin/mktemp" <<-'EOF'
		#!/bin/sh
		[ "$*" = -d ] && mkdir "$FAKE/work" && echo "$FAKE/work"
	EOF
	# sleep keeps what it was asked for. The sampler's own waits a little, so
	# that it does not fill the machine.
	REAL_SLEEP=$(command -v sleep)
	cat > "$FAKE/bin/sleep" <<-'EOF'
		#!/bin/sh
		echo "$1" >> "$FAKE/sleeps"
		[ "$1" = 5 ] || exec "$REAL_SLEEP" 0.02
	EOF
	chmod +x "$FAKE/rebuild.sh" "$FAKE/record-head.sh" "$FAKE"/bin/*
	export FAKE REAL_SLEEP REAL_AWK

	# A stack ready for a rebuild, which then passes.
	echo '{"writing": 0, "stale": 5}' > "$FAKE/index"
	memory 1500 60
	restarts 0 0
	kills 0
	printf '100000\t/meili_data\n' > "$FAKE/disk"
	ended '{}'
	echo '{"total": 3, "results": [
		{"enqueuedAt": "2027-01-10T09:03:00.5Z", "finishedAt": "2027-01-10T09:03:20.1Z"},
		{"enqueuedAt": "2027-01-10T09:02:00.123456Z", "finishedAt": "2027-01-10T09:02:45.9Z"},
		{"enqueuedAt": "2027-01-10T09:01:00Z", "finishedAt": "2027-01-10T09:01:01Z"}]}' > "$FAKE/writes"
	during <<-'EOF'
		printf '20000000\t/meili_data\n' > "$FAKE/disk"
		echo "Rebuilt 5 members."
	EOF
}

# A script that a test did not end would go on reading the memory.
teardown() {
	pkill -f "$FAKE/rebuild.sh" || true
}

# memory AVAILABLE HELD makes the machine's available memory and Meilisearch's
# own, in MB.
memory() {
	printf 'MemTotal: 2000000 kB\nMemAvailable: %s kB\n' $(($1 * 1000000 / 1024 + 1)) > "$FAKE/meminfo"
	printf 'anon %s\nfile 900000000\n' $(($2 * 1000000)) > "$FAKE/memory.stat"
}

# restarts MEILISEARCH AMPLOP [PROXY_STOPPED] and kills POSTGRES make the
# counts Docker and Linux give. In the file restarts each container has a
# line: its ID, its service, its restarts, and whether it is stopped. The ID
# of one that docker compose run made ends in -run.
restarts() {
	printf '%s\n' "id1 meilisearch $1 0" "id2 amplop $2 0" "id3 proxy 0 ${3:-0}" > "$FAKE/restarts"
}
kills() {
	printf '%s\n' "low 0" "oom 4" "oom_kill $1" "oom_group_kill 0" > "$FAKE/memory.events"
}

# ended CHANGED makes the database's answer about the rebuild one that has
# ended, with the fields of the JSON object CHANGED in place of its own.
ended() {
	jq -nc --argjson changed "$1" '{now: "2027-01-10T09:30:00.000Z",
		run: ({running: false, status: "SUCCESS", seconds: 1760, beside: null} + $changed)}' > "$FAKE/run"
}

# until_true COMMAND ... waits until COMMAND passes, and fails after about ten
# seconds, so that a script that no longer reads the memory fails its test.
until_true() {
	local tries=500
	until "$@"; do
		tries=$((tries - 1))
		[ "$tries" -gt 0 ] || { echo "it never happened: $*" >&2; return 1; }
		"$REAL_SLEEP" 0.02
	done
}

# readings_are COUNT passes once COUNT readings of the memory have ended.
readings_are() {
	local ended
	ended=$(wc -l < "$FAKE/readings")
	[ "$ended" -ge "$1" ]
}

# read_since waits until the script has read the memory anew: the first
# reading that ends from now on may have begun before, the second has not.
read_since() {
	local ended
	ended=$(wc -l < "$FAKE/readings")
	until_true readings_are $((ended + 2))
}

# during makes the rebuild do the commands on standard input, which may use
# the functions above.
during() {
	{
		declare -f memory restarts kills until_true readings_are read_since
		cat
	} > "$FAKE/during"
}

# rebuild runs the script for a record named Trial, its standard output
# alone in $output and the rest in $stderr.
rebuild() {
	run --separate-stderr env PATH="$FAKE/bin:$PATH" "$FAKE/rebuild.sh" "Trial"
}

# no_record WORDS passes if the last run printed no record, and said WORDS.
no_record() {
	[ "$status" -ne 0 ]
	[ -z "$output" ]
	[[ "$stderr" == *"$1"* ]]
}

# failed_as WHY passes if the last run printed its record, marked failed for
# the reason WHY, and gave that reason last on standard error too.
failed_as() {
	[ "$status" -eq 1 ]
	[[ "$output" == "# Trial"* ]]
	[[ "$output" == *"**Failed: $1.**"* ]]
	[[ "$output" == *"What \`rebuild-search\` printed:"* ]]
	[ "${stderr_lines[-1]}" = "rebuild.sh: failed: $1" ]
}

# row passes if the record has a row of the name $1 that says $2.
row() {
	grep -qxF "| $1 | $2 |" <<< "$output" || {
		echo "no row \"| $1 | $2 |\" in:"
		printf '%s\n' "$output"
		return 1
	}
}

@test "a rebuild that passes prints the whole record" {
	rebuild

	[ "$status" -eq 0 ]
	# How often the memory was read depends on the machine's speed.
	printf '%s\n' "$output" | sed -E 's/read [0-9]+ times/read N times/' > "$BATS_TEST_TMPDIR/record.md"
	diff -u - "$BATS_TEST_TMPDIR/record.md" <<-'EOF'
		# Trial

		The head.

		**Passed.**

		## The rebuild

		| | |
		|---|---|
		| Started | 2027-01-10T09:00:00.250Z |
		| Time, from queued to ended | 29 minutes 20 seconds |
		| Memory | 1500 MB available on the machine at the least, 60 MB held by Meilisearch at the most, read N times |
		| Killed or restarted | none |
		| Writes to Meilisearch | 3, the longest 45 s from sent to applied, and 0 still waited at the end |
		| Search index on the disk | 102.4MB before, 20.48GB after |
		| Other jobs that wrote to the index | none |

		What `rebuild-search` printed:

		```text
		Rebuilt 5 members.
		```
	EOF
	# Nothing of the script's own is left behind.
	[ ! -e "$FAKE/work" ]
	run pgrep -f "$FAKE/rebuild.sh"
	[ "$status" -eq 1 ]
}

@test "a rebuild without a title is refused" {
	run env PATH="$FAKE/bin:$PATH" "$FAKE/rebuild.sh"

	[ "$status" -eq 64 ]
	[[ "$output" == *'usage: rebuild.sh "TITLE"'* ]]
	[ ! -e "$FAKE/asked" ]
}

@test "a stack with no head is not rebuilt" {
	touch "$FAKE/no-head"

	rebuild

	no_record "the seeding was stopped"
	[ ! -e "$FAKE/asked" ]
}

@test "an index that a job still writes is not rebuilt" {
	for writing in 2 null; do
		echo "{\"writing\": $writing, \"stale\": 0}" > "$FAKE/index"

		rebuild

		no_record "rebuild.sh: $writing jobs still write to the search index"
		[ ! -e "$FAKE/asked" ]
	done
	# Of any time and any member.
	diff -u - "$FAKE/index.parameters" <<< "\\bind '-infinity' '[]'"
}

@test "nothing is rebuilt when a part of the record cannot be read" {
	for part in index clock containers restarts kills disk memory; do
		echo 1 > "$FAKE/fails-$part"

		rebuild

		no_record "docker cannot tell: $part"
		[ ! -e "$FAKE/asked" ]
	done
}

@test "nothing is rebuilt when Linux gives no count or no memory" {
	for file in memory.events memory.stat meminfo; do
		mv "$FAKE/$file" "$FAKE/kept"
		echo "other 0" > "$FAKE/$file"

		rebuild

		[ "$status" -ne 0 ]
		[ -z "$output" ]
		[ ! -e "$FAKE/asked" ]
		mv "$FAKE/kept" "$FAKE/$file"
	done
}

@test "the least memory available and the most held are of the whole rebuild" {
	during <<-'EOF'
		memory 713 90; read_since
		memory 900 368; read_since
		memory 1400 70; read_since
	EOF

	rebuild

	[ "$status" -eq 0 ]
	[[ "$output" == *"| Memory | 713 MB available on the machine at the least, 368 MB held by Meilisearch at the most, read "* ]]
}

@test "memory is read again after a Meilisearch that was away" {
	during <<-'EOF'
		echo 2 > "$FAKE/fails-memory"
		until_true grep -qx 0 "$FAKE/fails-memory"
		memory 640 60; read_since
	EOF

	rebuild

	[ "$status" -eq 0 ]
	[[ "$output" == *"| Memory | 640 MB available"* ]]
	# A second before each reading, and after each of the two that failed.
	readings=$(wc -l < "$FAKE/readings")
	waits=$(grep -cx 1 "$FAKE/sleeps")
	[ "$waits" -ge $((readings + 2)) ]
}

@test "memory read after the rebuild ended does not count" {
	# As the last readings in the container do, which outlive the sampler.
	cat > "$FAKE/after" <<-'EOF'
		echo "300 999" >> "$FAKE/work/memory"
	EOF

	rebuild

	[ "$status" -eq 0 ]
	[[ "$output" == *"| Memory | 1500 MB available on the machine at the least, 60 MB held by Meilisearch at the most, read "* ]]
}

@test "a service that was killed fails the rebuild and is named" {
	restarts 1 0
	during <<< 'restarts 3 1'

	rebuild

	failed_as "killed or restarted: meilisearch restarted: 2, amplop restarted: 1"
	row "Killed or restarted" "meilisearch restarted: 2, amplop restarted: 1"
}

@test "a service that was killed and stays stopped fails the rebuild and is named" {
	during <<< 'restarts 0 0 1'

	rebuild

	failed_as "killed or restarted: proxy stopped: 1"
}

@test "a container that docker compose run left behind is not taken for a kill" {
	# Docker may list it before or after its service's own container.
	restarts 0 1
	mv "$FAKE/restarts" "$FAKE/own"
	echo "id2-run amplop 0 1" > "$FAKE/left"
	for order in "left own" "own left"; do
		(cd "$FAKE" && for part in $order; do cat "$part"; done) > "$FAKE/restarts"

		rebuild

		[ "$status" -eq 0 ]
		row "Killed or restarted" "none"
	done
}

@test "a service that stopped is named beside a container that docker compose run left behind" {
	echo "id3-run proxy 0 1" >> "$FAKE/restarts"
	during <<-'EOF'
		restarts 0 0 1
		echo "id3-run proxy 0 1" >> "$FAKE/restarts"
	EOF

	rebuild

	failed_as "killed or restarted: proxy stopped: 1"
}

@test "a container that was made anew meanwhile leaves no record, and is named" {
	# Its counts began again at 0, so a kill before that would not show.
	during <<-'EOF'
		sed "s/^id2 /id4 /" "$FAKE/restarts" > "$FAKE/anew"
		mv "$FAKE/anew" "$FAKE/restarts"
	EOF

	rebuild

	no_record "no such object: id2"
	no_record "rebuild.sh: Docker does not say what was killed, so there is no record"
}

@test "a rebuild-search that was killed fails the rebuild and is named" {
	during <<< 'restarts 1 0; echo Killed; exit 137'

	rebuild

	failed_as "killed or restarted: meilisearch restarted: 1, rebuild-search killed: 1"
}

@test "a process PostgreSQL lost fails the rebuild and is named" {
	kills 1
	during <<< 'kills 2'

	rebuild

	failed_as "killed or restarted: postgres processes killed: 1"
}

@test "a kill from before the rebuild does not fail it" {
	restarts 2 1 1
	kills 3

	rebuild

	[ "$status" -eq 0 ]
	row "Killed or restarted" "none"
}

@test "a rebuild that failed prints its record, marked" {
	for ending in ERROR MAX_RECOVERY_ATTEMPTS_EXCEEDED; do
		ended "{\"status\": \"$ending\"}"
		during <<< 'echo "search rebuild failed for 1 of 5 members"; exit 1'

		rebuild

		failed_as "the rebuild ended as $ending"
		[[ "$output" == *"search rebuild failed for 1 of 5 members"* ]]
	done
}

@test "a failed rebuild gives every reason" {
	ended '{"status": "ERROR"}'
	during <<< 'kills 1; exit 1'

	rebuild

	failed_as "the rebuild ended as ERROR; killed or restarted: postgres processes killed: 1"
}

@test "a rebuild that outlasts the command's wait is measured to its end" {
	ended '{"seconds": 8000}'
	mv "$FAKE/run" "$FAKE/last"
	running='{"now": "2027-01-10T11:00:05.000Z", "run": {"running": true, "status": "PENDING", "seconds": null, "beside": null}}'
	{ printf '%s\n' "$running" "$running"; cat "$FAKE/last"; } > "$FAKE/run"
	during <<< 'echo "stopped waiting for search rebuild 1, which goes on in the worker" >&2; exit 1'

	rebuild

	[ "$status" -eq 0 ]
	[[ "$output" == *"**Passed.**"* ]]
	row "Time, from queued to ended" "133 minutes 20 seconds"
	[[ "$output" == *"stopped waiting for search rebuild 1"* ]]
	# Said once, however often the database was asked.
	times=$(grep -c "the rebuild goes on: waiting for it" <<< "$stderr")
	[ "$times" -eq 1 ]
	# Asked every five seconds, and the memory read every second.
	waits=$(sort "$FAKE/sleeps" | uniq -c | awk '$2 != 1 {print $2 ": " $1}')
	[ "$waits" = "5: 2" ]
}

@test "the rebuild asked about is the one since the start" {
	rebuild

	[ "$status" -eq 0 ]
	diff -u - "$FAKE/run.parameters" <<< "\\bind '2027-01-10T09:00:00.250Z'"
	# The whole line: other programs can read a command line, so the search
	# index's key must not be on it.
	asked=$(cat "$FAKE/curl")
	[ "$asked" = "--fail --silent --show-error -H @- http://127.0.0.1:7700/tasks?limit=10000&types=documentAdditionOrUpdate,documentDeletion&afterEnqueuedAt=2027-01-10T09:00:00.250Z" ]
}

@test "a command that queued no rebuild leaves no record, and says why" {
	echo '{"now": "2027-01-10T09:00:01.000Z", "run": null}' > "$FAKE/run"
	during <<< 'echo "service \"amplop\" is not running" >&2; exit 1'

	rebuild

	no_record "rebuild-search ended with exit code 1 and queued no rebuild, so there is no record."
	[[ "$stderr" == *'service "amplop" is not running'* ]]
}

@test "a service that is starting again is asked again" {
	for part in run restarts kills writes disk; do
		during <<< "echo 59 > \"\$FAKE/fails-$part\""

		rebuild

		[ "$status" -eq 0 ]
		[[ "$output" == *"**Passed.**"* ]]
	done
}

@test "a service that stays away for five minutes leaves no half record" {
	for part in run restarts kills writes disk; do
		during <<< "echo 60 > \"\$FAKE/fails-$part\"; : > \"\$FAKE/sleeps\""

		rebuild

		no_record "so there is no record"
		# 59 waits of five seconds, and the time of 60 questions.
		waits=$(grep -cx 5 "$FAKE/sleeps")
		[ "$waits" -eq 59 ]
	done
}

@test "a write that still waits counts with its wait so far" {
	echo '{"total": 2, "results": [
		{"enqueuedAt": "2027-01-10T09:28:00Z", "finishedAt": null},
		{"enqueuedAt": "2027-01-10T09:02:00Z", "finishedAt": "2027-01-10T09:02:45Z"}]}' > "$FAKE/writes"

	rebuild

	[ "$status" -eq 0 ]
	row "Writes to Meilisearch" "2, the longest 120 s from sent to applied, and 1 still waited at the end"
}

@test "a rebuild that wrote nothing says so" {
	echo '{"total": 0, "results": []}' > "$FAKE/writes"

	rebuild

	[ "$status" -eq 0 ]
	row "Writes to Meilisearch" "none"
}

@test "more writes than the script asks for leave no record" {
	echo '{"total": 10001, "results": []}' > "$FAKE/writes"

	rebuild

	no_record "Meilisearch lists only some of its 10001 writes"
}

@test "another job that wrote to the index meanwhile is named" {
	ended '{"beside": "amplop.search-indexing, amplop.search-rebuild.nightly"}'

	rebuild

	[ "$status" -eq 0 ]
	row "Other jobs that wrote to the index" "amplop.search-indexing, amplop.search-rebuild.nightly"
}

@test "a query that cannot be read fails, and is not sent empty" {
	# As in the loop of again, set -e does not hold in a condition.
	run env PATH="$FAKE/bin:$PATH" folder="$FAKE" sh -euc '. "$folder/stack.sh"; ask gone.sql infinity || exit 3'

	[ "$status" -eq 3 ]
	[ ! -e "$FAKE/query" ]
}

@test "what Docker itself warns of stays out of the record" {
	rebuild

	[ "$status" -eq 0 ]
	[[ "$output" != *ecretpart* ]]
}

@test "a script that is stopped leaves no record and does not go on reading" {
	for signal in HUP INT TERM; do
		during <<< "kill -$signal \"\$PPID\""

		rebuild

		[ "$status" -eq 130 ]
		[ -z "$output" ]
		[ ! -e "$FAKE/work" ]
		run pgrep -f "$FAKE/rebuild.sh"
		[ "$status" -eq 1 ]
	done
}
