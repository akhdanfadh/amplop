#!/usr/bin/env bats
# Tests what measure/run.sh does with each thing it can find: which stacks it
# puts no load on, what it asks the database, what makes a run fail, and what
# the record then says. A fake docker answers for the stack, and a fake
# record-head.sh for the head, which record-head.bats tests. The queries'
# answers are held by measure_test.go in backend/internal/mail/mailjobs, and
# the load is make check-measure's. Needs jq. make check-scripts runs it.

load ../scripts/on-failure

bats_require_minimum_version 1.5.0

setup() {
	# A pipeline fails when any command in it fails, not only its last.
	set -o pipefail

	# run.sh and stack.sh beside a fake record-head.sh.
	FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$FAKE/bin"
	cp "$BATS_TEST_DIRNAME/run.sh" "$BATS_TEST_DIRNAME/stack.sh" "$BATS_TEST_DIRNAME/index.sql" "$BATS_TEST_DIRNAME/jobs.sql" "$FAKE"
	cat > "$FAKE/record-head.sh" <<-'EOF'
		#!/bin/sh
		[ ! -e "$FAKE/no-head" ] || { echo "the seeding was stopped" >&2; exit 1; }
		printf '# %s\n\nThe head.\n' "$1"
	EOF

	# docker prints the file that answers its arguments. It keeps the
	# parameters each query is asked with, and the arguments the load is
	# started with. A query other than a whole file of measure/ has no answer.
	# What it runs in the search index's container meets a fake curl.
	cat > "$FAKE/bin/docker" <<-'EOF'
		#!/bin/sh
		case $* in
		"compose cp amplop:/var/lib/amplop/content/seed.json -") cat "$FAKE/seed.tar" ;;
		"compose exec -T meilisearch sh -c "*) MEILI_MASTER_KEY=the-key sh -c "$7" ;;
		"compose exec -T postgres psql -U amplop -d amplop -v ON_ERROR_STOP=1 -At")
			read -r parameters
			cat > "$FAKE/query"
			for name in index jobs; do
				if cmp -s "$FAKE/query" "$FAKE/$name.sql"; then
					printf '%s\n' "$parameters" > "$FAKE/$name.parameters"
					cat "$FAKE/$name"
					exit
				fi
			done
			echo "unexpected query" >&2
			exit 1
			;;
		"compose run "*" k6 run "*)
			printf '%s\n' "$*" > "$FAKE/load"
			echo "The numbers of the load."
			exit "$(cat "$FAKE/k6")"
			;;
		"compose ps -q amplop") echo ours1 ;;
		"inspect ours1") echo '[{"Created": "2027-01-10T08:00:00Z"}]' ;;
		*) echo "unexpected: docker $*" >&2; exit 1 ;;
		esac
	EOF
	# curl answers as Meilisearch does at /stats, once a header it reads from
	# standard input or its command line has the key.
	cat > "$FAKE/bin/curl" <<-'EOF'
		#!/bin/sh
		printf '%s\n' "$*" > "$FAKE/curl"
		case $* in *" http://127.0.0.1:7700/stats") ;; *) exit 22 ;; esac
		case "$* $(cat)" in
		*"Authorization: Bearer the-key"*) cat "$FAKE/stats" ;;
		*) exit 22 ;;
		esac
	EOF
	# It is 09:00 until the load is sent, and 09:12 from then on.
	cat > "$FAKE/bin/date" <<-'EOF'
		#!/bin/sh
		[ "$*" = "-u +%Y-%m-%dT%H:%M:%SZ" ] || { echo "unexpected: date $*" >&2; exit 1; }
		[ -e "$FAKE/load" ] && echo 2027-01-10T09:12:00Z || echo 2027-01-10T09:00:00Z
	EOF
	chmod +x "$FAKE/run.sh" "$FAKE/record-head.sh" "$FAKE/bin/docker" "$FAKE/bin/curl" "$FAKE/bin/date"
	export FAKE

	# A stack ready for a run, which then passes.
	facts '{}'
	echo '{"indexes": {"messages_1": {"numberOfDocuments": 2000}, "messages_2": {"numberOfDocuments": 2000}, "messages_3": {"numberOfDocuments": 2000},
		"messages_4": {"numberOfDocuments": 2000}, "messages_5": {"numberOfDocuments": 2100}}}' > "$FAKE/stats"
	echo '{"writing": 0, "stale": 0}' > "$FAKE/index"
	echo 0 > "$FAKE/k6"
	jobs '{}'
}

# facts CHANGED packs the facts of a seeding, with the fields of the JSON
# object CHANGED in place of its own, as docker compose cp gives them.
facts() {
	jq -n --argjson changed "$1" '{members: 5, addresses: ["member1@amplop.example", "member2@amplop.example"], messagesPerMember: 2000, archiveSha256: "aaa",
		finishedAt: "2027-01-08T10:00:00Z", changedAt: null} + $changed' > "$BATS_TEST_TMPDIR/seed.json"
	tar -cf "$FAKE/seed.tar" -C "$BATS_TEST_TMPDIR" seed.json
}

# jobs CHANGED makes the database's answer about the jobs, with the fields
# of the JSON object CHANGED in place of a quiet run's.
jobs() {
	jq -n --argjson changed "$1" '{syncing: 5, changes: 2980, waiting: 1738, lag: 245, slowest: 265.5,
		failed: null, nightly: null, sweep: null} + $changed' > "$FAKE/jobs"
}

# measure runs the script for a record named Trial, its standard output
# alone in $output and the rest in $stderr.
measure() {
	run --separate-stderr env PATH="$FAKE/bin:$PATH" "$FAKE/run.sh" "$@" "Trial"
}

# refused passes if the last run put no load on the stack, printed no
# record, and said $1.
refused() {
	[ "$status" -eq 1 ]
	[ -z "$output" ]
	[[ "$stderr" == *"run.sh: $1"* ]]
	[ ! -e "$FAKE/load" ]
}

# failed_as passes if the last run printed its record, marked failed for the
# reason $1, and gave that reason last on standard error too.
failed_as() {
	[ "$status" -eq 1 ]
	[[ "$output" == "# Trial"* ]]
	[[ "$output" == *"**Failed: $1.**"* ]]
	[[ "$output" == *"The numbers of the load."* ]]
	[ "${stderr_lines[-1]}" = "run.sh: failed: $1" ]
}

# row passes if the record has a row of the name $1 that says $2.
row() {
	grep -qxF "| $1 | $2 |" <<< "$output" || {
		echo "no row \"| $1 | $2 |\" in:"
		printf '%s\n' "$output"
		return 1
	}
}

@test "a run that passes prints the whole record" {
	measure

	[ "$status" -eq 0 ]
	diff -u - /dev/fd/3 3<<< "$output" <<-'EOF'
		# Trial

		The head.

		**Passed.**

		The numbers of the load.

		## What amplop did meanwhile

		| | |
		|---|---|
		| The load started | 2027-01-10T09:00:00Z |
		| Second accounts that synced in every minute | 5 of 5 |
		| How far search was behind | 2980 changes: 95 of 100 waited at most 245 s for the index, the slowest 265.5 s, and 1738 still waited at the end |
		| Nightly work during the load | none |
		| The daily sweep of the content folder | not measured: it checks only files older than 24 hours, and none has run since these were |
	EOF
}

@test "a whole run holds 300 ms for a list or a message and 1 second for a search" {
	# The limits and the ten minutes are https://github.com/akhdanfadh/amplop/issues/35's.
	measure

	[ "$status" -eq 0 ]
	load=$(cat "$FAKE/load")
	[[ "$load" == *" -e READ_LIMIT=300 "* ]]
	[[ "$load" == *" -e SEARCH_LIMIT=1000 "* ]]
	[[ "$load" == *" -e MEASURED_SECONDS=600 "* ]]
	[[ "$load" == *" -e WARM_UP_SECONDS=120 "* ]]
}

@test "a quick run holds no limit and says that it is no record" {
	measure --quick

	[ "$status" -eq 0 ]
	load=$(cat "$FAKE/load")
	[[ "$load" == *" -e READ_LIMIT=0 "* ]]
	[[ "$load" == *" -e SEARCH_LIMIT=0 "* ]]
	[[ "$output" == *"**A quick run, which holds no time limit: not a record.**"* ]]
}

@test "a run without a title is refused" {
	run env PATH="$FAKE/bin:$PATH" "$FAKE/run.sh" --quick

	[ "$status" -eq 64 ]
	[[ "$output" == *'usage: run.sh [--quick] "TITLE"'* ]]
}

@test "a stack with no head gets no load" {
	touch "$FAKE/no-head"

	measure

	[ "$status" -ne 0 ]
	[ -z "$output" ]
	[ ! -e "$FAKE/load" ]
}

@test "a stack without five members gets no load" {
	for members in 4 6; do
		facts "{\"members\": $members}"

		measure

		refused "the load is five members, and this stack has $members"
	done
}

@test "mail of made-up words gets no whole run" {
	facts '{"archiveSha256": ""}'

	measure

	refused "this stack's mail is of made-up words"
}

@test "a quick run takes mail of made-up words" {
	facts '{"archiveSha256": ""}'

	measure --quick

	[ "$status" -eq 0 ]
}

@test "an index without all of the mail gets no load" {
	for stats in '{"indexes": {}}' "$(jq '.indexes.messages_3.numberOfDocuments = 1999' "$FAKE/stats")"; do
		printf '%s\n' "$stats" > "$FAKE/stats"

		measure

		refused "the search index lacks mail: run docker compose exec -T amplop amplop rebuild-search first"
	done
}

@test "the search index's key is on no command line, where other programs can read it" {
	measure

	[ "$status" -eq 0 ]
	run grep the-key "$FAKE/curl"
	[ "$status" -eq 1 ]
}

@test "a member somebody added, who has no mail, holds no run up" {
	jq '.indexes.messages_6.numberOfDocuments = 0' "$FAKE/stats" > "$FAKE/added"
	mv "$FAKE/added" "$FAKE/stats"

	measure

	[ "$status" -eq 0 ]
}

@test "an index that a job still writes gets no load" {
	# Also stale while a rebuild runs, which ends by itself.
	for stale in 0 5; do
		echo "{\"writing\": 1, \"stale\": $stale}" > "$FAKE/index"

		measure

		refused "1 jobs still write to the search index"
		[[ "$stderr" == *"wait until none does"* ]]
	done
}

@test "an index older than the mail gets no load" {
	echo '{"writing": 0, "stale": 2}' > "$FAKE/index"

	measure

	refused "the search index of 2 members is older than their mail: run docker compose exec -T amplop amplop rebuild-search first"
}

@test "an answer that is no number gets no load" {
	for answer in '{"writing": null, "stale": 0}' '{"writing": 0, "stale": null}'; do
		echo "$answer" > "$FAKE/index"

		measure

		[ "$status" -eq 1 ]
		[ -z "$output" ]
		[ ! -e "$FAKE/load" ]
	done
}

@test "the database is asked of this mail, this load, and this container" {
	for changed in null '"2027-01-09T11:00:00Z"'; do
		rm -f "${FAKE:?}/load"
		facts "{\"changedAt\": $changed}"
		written=2027-01-08T10:00:00Z
		[ "$changed" = null ] || written=2027-01-09T11:00:00Z

		measure

		[ "$status" -eq 0 ]
		diff -u - "$FAKE/index.parameters" <<< "\\bind '$written' '[\"member1@amplop.example\",\"member2@amplop.example\"]'"
		# From before the load: a job that failed during it would else be missed.
		diff -u - "$FAKE/jobs.parameters" <<< "\\bind '2027-01-10T09:00:00Z' '600' '$written' '2027-01-10T08:00:00Z'"
	done
}

@test "a quick run asks for its own shorter time" {
	measure --quick

	[ "$status" -eq 0 ]
	grep -qE "^.bind '[^']+' '30' '" "$FAKE/jobs.parameters"
}

@test "a limit exceeded, a wrong answer, or a load cut short fails the run" {
	# k6's exit code when a threshold failed:
	# https://grafana.com/docs/k6/latest/using-k6/thresholds/
	echo 99 > "$FAKE/k6"

	measure

	failed_as "a limit was exceeded, an answer was not the expected one, or part of the load was not sent, as shown below"
}

@test "a load that broke leaves no record" {
	for code in 1 107; do
		echo "$code" > "$FAKE/k6"

		measure

		[ "$status" -eq 1 ]
		[ -z "$output" ]
		[[ "$stderr" == *"k6 ended with exit code $code, so there is no record"* ]]
	done
}

@test "a second account that stopped syncing fails the run" {
	jobs '{"syncing": 4}'

	measure

	failed_as "in some minute mail synced for only 4 of the 5 second accounts"
	row "Second accounts that synced in every minute" "4 of 5"
}

@test "a run that cannot tell how many accounts synced fails" {
	jobs '{"syncing": null}'

	measure

	failed_as "in some minute mail synced for only null of the 5 second accounts"
}

@test "a background job that ended in an error fails the run" {
	jobs '{"failed": "amplop.sync"}'

	measure

	failed_as "background jobs ended in an error: amplop.sync"
}

@test "a failed run gives every reason" {
	echo 99 > "$FAKE/k6"
	jobs '{"syncing": 0, "failed": "amplop.sync", "changes": 0, "lag": null, "slowest": null, "waiting": 0}'

	measure

	failed_as "a limit was exceeded, an answer was not the expected one, or part of the load was not sent, as shown below; in some minute mail synced for only 0 of the 5 second accounts; background jobs ended in an error: amplop.sync"
	row "How far search was behind" "no mail was saved"
}

@test "nightly work during the load is named" {
	jobs '{"nightly": "amplop.search-rebuild.nightly"}'

	measure

	[ "$status" -eq 0 ]
	row "Nightly work during the load" "amplop.search-rebuild.nightly"
}

@test "the last sweep's time is given" {
	jobs '{"sweep": {"began": "2027-01-10 02:00", "seconds": 41.2, "earlier": false}}'

	measure

	[ "$status" -eq 0 ]
	row "The daily sweep of the content folder" "41.2 s, on 2027-01-10 02:00 UTC"
}

@test "a sweep that an earlier container ran is marked so" {
	jobs '{"sweep": {"began": "2027-01-10 02:00", "seconds": 41.2, "earlier": true}}'

	measure

	[ "$status" -eq 0 ]
	row "The daily sweep of the content folder" "41.2 s, on 2027-01-10 02:00 UTC, by an earlier container of amplop than the one measured"
}
