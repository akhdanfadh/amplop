#!/bin/sh
# Puts the load of measure/run.js on the running stack that Compose's own
# variables name (COMPOSE_FILE, COMPOSE_ENV_FILES), and prints the record of
# it, a Markdown file for measure/records. Progress goes to standard error.
# It fails when a limit was exceeded or something else went wrong; every run
# whose load ran to its end prints its record, with why it failed.
# With --quick it takes under a minute and holds no time limit: to try the
# files, never for a record.
# README.md says what must stand first. Needs jq. Example:
#   measure/run.sh "Lists and searches at the laptop size" > measure/records/2027-01-03-lists-and-searches-laptop.md
set -eu

usage() {
	echo 'usage: run.sh [--quick] "TITLE"' >&2
	exit 64
}
quick=
if [ "${1:-}" = --quick ]; then
	quick=1
	shift
fi
[ $# -eq 1 ] || usage
title=$1
if [ -n "$quick" ]; then
	# Longer than a page of a sync takes, 25 seconds, so one is saved well
	# inside the load: listPageSize and fetchUnitsPerMinute in
	# backend/internal/mail/provider/google/messages.go.
	warm_up=10 measured=30 read_limit=0 search_limit=0
else
	# The ten minutes and the limits, in milliseconds for 95 of 100
	# requests: https://github.com/akhdanfadh/amplop/issues/35.
	warm_up=120 measured=600 read_limit=300 search_limit=1000
fi

folder=$(dirname "$0")
stop() {
	echo "run.sh: $1" >&2
	exit 1
}
# ask FILE VALUE ... prints the database's answer to the query in FILE,
# whose parameters $1, $2, and so on are the VALUEs.
ask() {
	query=$(cat "$folder/$1")
	shift
	{
		printf '\\bind'
		printf " '%s'" "$@"
		printf '\n%s\n' "$query"
	} | docker compose exec -T postgres psql -U amplop -d amplop -v ON_ERROR_STOP=1 -At
}

# 1. The head, which also refuses a stack that was not seeded whole. Before
# the load, so what it says of the machine is not the run's own.
head=$("$folder/record-head.sh" "$title")
archive=$(mktemp)
trap 'rm -f "$archive"' EXIT
docker compose cp amplop:/var/lib/amplop/content/seed.json - > "$archive"
facts=$(tar -xOf "$archive")
fact() { printf '%s' "$facts" | jq -r "$1"; }
members=$(fact .members)
source=$(fact .archiveSha256)
# The last write of the mail, which the sweep's age counts from.
written=$(fact '.changedAt // .finishedAt')
# As many as measure/emulate.config.mjs has accounts for.
[ "$members" = 5 ] || stop "the load is five members, and this stack has $members"
if [ -z "$source" ] && [ -z "$quick" ]; then
	stop "this stack's mail is of made-up words: seed one with the archive's for a record, or try the files with --quick"
fi

# 2. The index: one still being written is slow for another reason than the
# load, while a search over an index without the mail, or of the mail as it
# was before it changed, is fast, and would pass.
addresses=$(fact '.addresses | tojson')
index=$(ask index.sql "$written" "$addresses")
writing=$(printf '%s' "$index" | jq -r .writing)
[ "$writing" = 0 ] || stop "$writing jobs still write to the search index, e.g. an earlier run's or a rebuild's: wait until none does"
rebuild="run docker compose exec -T amplop amplop rebuild-search first"
stale=$(printf '%s' "$index" | jq -r .stale)
[ "$stale" = 0 ] || stop "the search index of $stale members is older than their mail: $rebuild"
# The database cannot tell whether the index is still there. The key goes to
# curl on standard input: other programs can read a command line.
# shellcheck disable=SC2016 # The container's shell reads the key.
stats=$(docker compose exec -T meilisearch sh -c \
	'printf "Authorization: Bearer %s" "$MEILI_MASTER_KEY" |
		curl --fail --silent --show-error -H @- http://127.0.0.1:7700/stats' </dev/null)
# Each member has an index of their own; one somebody added may have no mail.
whole=$(jq -n --argjson facts "$facts" --argjson stats "$stats" '
	[$stats.indexes[] | select(.numberOfDocuments >= $facts.messagesPerMember)] | length >= $facts.members')
[ "$whole" = true ] || stop "the search index lacks mail: $rebuild"

# 3. The load. k6 exits with 99 when a threshold failed, and prints its
# part of the record then too.
echo "run.sh: the load runs for $((warm_up + measured)) seconds" >&2
# Read before the load: a job that failed since then failed during it.
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
status=0
load=$(docker compose run --rm -T --no-deps -e READ_LIMIT="$read_limit" -e SEARCH_LIMIT="$search_limit" \
	-e WARM_UP_SECONDS="$warm_up" -e MEASURED_SECONDS="$measured" k6 run --quiet /run.js </dev/null) || status=$?
case $status in
0 | 99) ;;
*) stop "k6 ended with exit code $status, so there is no record" ;;
esac

# 4. What the jobs did meanwhile, and the last sweep of the content folder
# that found all the mail old enough to check. The sweep may be of an
# earlier build than the one just measured.
amplop=$(docker compose ps -q amplop)
container=$(docker inspect "$amplop")
created=$(printf '%s' "$container" | jq -r '.[0].Created')
jobs=$(ask jobs.sql "$started" "$measured" "$written" "$created")
value() { printf '%s' "$jobs" | jq -r "$1"; }
syncing=$(value .syncing)
errors=$(value '.failed // "none"')
nightly=$(value '.nightly // "none"')
lag=$(value 'if .changes == 0 then "no mail was saved" else
	"\(.changes) changes: 95 of 100 waited at most \(.lag) s for the index, the slowest \(.slowest) s, and \(.waiting) still waited at the end" end')
sweep=$(value 'if .sweep then "\(.sweep.seconds) s, on \(.sweep.began) UTC\(if .sweep.earlier then ", by an earlier container of amplop than the one measured" else "" end)" else
	"not measured: it checks only files older than 24 hours, and none has run since these were" end')

# 5. The record.
failed=
if [ "$status" -ne 0 ]; then
	failed="a limit was exceeded, an answer was not the expected one, or part of the load was not sent, as shown below"
fi
# Compared as text: -ne on what is no number, e.g. null, would pass.
if [ "$syncing" != "$members" ]; then
	failed="${failed:+$failed; }in some minute mail synced for only $syncing of the $members second accounts"
fi
if [ "$errors" != none ]; then
	failed="${failed:+$failed; }background jobs ended in an error: $errors"
fi
printf '%s\n\n' "$head"
if [ -n "$quick" ]; then
	printf '**A quick run, which holds no time limit: not a record.**\n\n'
fi
if [ -n "$failed" ]; then
	printf '**Failed: %s.**\n\n' "$failed"
else
	printf '**Passed.**\n\n'
fi
cat <<EOT
$load

## What amplop did meanwhile

| | |
|---|---|
| The load started | $started |
| Second accounts that synced in every minute | $syncing of $members |
| How far search was behind | $lag |
| Nightly work during the load | $nightly |
| The daily sweep of the content folder | $sweep |
EOT
if [ -n "$failed" ]; then
	stop "failed: $failed"
fi
