#!/usr/bin/env bats
# Tests that fuzz-corpus.sh downloads the right run's corpus, and that
# every way it can find none leaves the fuzz to its seeds without failing.
# Each test runs a copy of the script with a fake gh, which answers from
# files the test writes and logs its calls, and a fake go, whose cache is
# a temporary folder. The fake gh runs the script's --jq filter with jq,
# as gh does with its own copy. Needs jq. make check-scripts runs it.

load on-failure

setup() {
	WORK="$BATS_TEST_TMPDIR/repo"
	FAKE="$BATS_TEST_TMPDIR/fake"
	mkdir -p "$WORK/scripts" "$FAKE/bin"
	cp "$BATS_TEST_DIRNAME/fuzz-corpus.sh" "$WORK/scripts/"
	touch "$FAKE/calls"
	echo '{"artifacts": []}' > "$FAKE/artifacts.json"
	CORPUS="$FAKE/cache/fuzz/amplop/internal/mail/messagecontent/FuzzSanitize"

	# gh logs each call. repo view prints the default branch, dev, or fails
	# when the file repo holds FAIL; api runs its --jq filter on the file
	# artifacts.json, or fails when it holds FAIL; run download fails when
	# the file download holds FAIL, else writes one input into the folder
	# after --dir; run list, which the script must not use, prints a run
	# no test chooses.
	cat > "$FAKE/bin/gh" <<-'EOF'
		#!/bin/sh
		echo "gh $*" >> "$FAKE/calls"
		case "$1 $2" in
		"repo view")
			[ "$(cat "$FAKE/repo" 2>/dev/null)" = FAIL ] && exit 1
			echo dev
			;;
		"api repos/"*)
			[ "$(cat "$FAKE/artifacts.json")" = FAIL ] && exit 1
			jq -r "$4" "$FAKE/artifacts.json"
			;;
		"run download")
			[ "$(cat "$FAKE/download" 2>/dev/null)" = FAIL ] && exit 1
			while [ "$1" != --dir ]; do shift; done
			echo "go test fuzz v1" > "$2/kept"
			;;
		"run list") echo 99 ;;
		esac
	EOF
	# go -C backend env GOCACHE: a temporary folder; go -C backend list:
	# the file package, else amplop's package path.
	cat > "$FAKE/bin/go" <<-'EOF'
		#!/bin/sh
		case "$3" in
		env) echo "$FAKE/cache" ;;
		list) cat "$FAKE/package" 2>/dev/null || echo amplop/internal/mail/messagecontent ;;
		esac
	EOF
	chmod +x "$FAKE/bin/"*
	export FAKE
}

# corpus runs the copied script with the fakes.
corpus() {
	run env PATH="$FAKE/bin:$PATH" /bin/sh "$WORK/scripts/fuzz-corpus.sh"
}

# artifacts RUN:CREATED[:BRANCH[:REPOSITORY[:EXPIRED]]]... sets the
# fuzz-corpus artifacts GitHub lists, in that order: each of run RUN,
# created on day CREATED of December 2026, on BRANCH (dev unless set),
# from repository REPOSITORY (1, this one, unless set), and EXPIRED
# (false unless set).
artifacts() {
	local list="" entry run created branch repository expired
	for entry in "$@"; do
		IFS=: read -r run created branch repository expired <<< "$entry"
		list="$list${list:+,}{\"expired\": ${expired:-false}, \"created_at\": \"2026-12-${created}T18:30:00Z\", \"workflow_run\": {\"id\": $run, \"head_branch\": \"${branch:-dev}\", \"repository_id\": 1, \"head_repository_id\": ${repository:-1}}}"
	done
	echo "{\"artifacts\": [$list]}" > "$FAKE/artifacts.json"
}

# downloaded passes if run $1's corpus was downloaded into Go's cache.
downloaded() {
	grep -q -F "gh run download $1 --name fuzz-corpus --dir $CORPUS" "$FAKE/calls"
	[ -f "$CORPUS/kept" ]
}

@test "the newest corpus is downloaded, whatever order GitHub lists them in" {
	artifacts 41:01 43:15 40:08
	corpus
	[ "$status" -eq 0 ]
	downloaded 43
	[[ "$output" == *"Downloaded run 43's fuzz corpus"* ]]
}

@test "every page of artifacts is read" {
	artifacts 41:01
	corpus
	[ "$status" -eq 0 ]
	grep -q -F -- "--paginate" "$FAKE/calls"
}

@test "a fork's corpus is never chosen" {
	artifacts 41:01 44:15:dev:2
	corpus
	[ "$status" -eq 0 ]
	downloaded 41
}

@test "a corpus kept on another branch is not chosen" {
	artifacts 41:01 44:15:try-weekly
	corpus
	[ "$status" -eq 0 ]
	downloaded 41
}

@test "an expired corpus is not chosen" {
	artifacts 41:01 44:15:dev:1:true
	corpus
	[ "$status" -eq 0 ]
	downloaded 41
}

@test "a run with a red job keeps its corpus chosen" {
	# Run 99 is the newest successful run gh run list would name.
	artifacts 42:15
	corpus
	[ "$status" -eq 0 ]
	downloaded 42
}

@test "a GitHub Actions step gets the corpus folder as its output" {
	run env PATH="$FAKE/bin:$PATH" GITHUB_OUTPUT="$FAKE/output" /bin/sh "$WORK/scripts/fuzz-corpus.sh"
	[ "$status" -eq 0 ]
	written=$(cat "$FAKE/output")
	[ "$written" = "corpus=$CORPUS" ]
}

@test "with no corpus kept it fuzzes from the seeds" {
	corpus
	[ "$status" -eq 0 ]
	[[ "$output" == *"No weekly run on dev has kept a fuzz corpus, so there is none to download. Fuzzing from the seeds."* ]]
	if grep -q "gh run download" "$FAKE/calls"; then
		return 1
	fi
}

@test "a failed download fuzzes from the seeds" {
	artifacts 42:15
	echo FAIL > "$FAKE/download"
	corpus
	[ "$status" -eq 0 ]
	[[ "$output" == *"Run 42's fuzz-corpus artifact could not be downloaded. Fuzzing from the seeds."* ]]
}

@test "gh unable to read the repository fuzzes from the seeds" {
	echo FAIL > "$FAKE/repo"
	corpus
	[ "$status" -eq 0 ]
	[[ "$output" == *"gh cannot read the repository, so no corpus is downloaded. Fuzzing from the seeds."* ]]
}

@test "gh unable to list the artifacts fuzzes from the seeds" {
	echo FAIL > "$FAKE/artifacts.json"
	corpus
	[ "$status" -eq 0 ]
	[[ "$output" == *"gh cannot list the repository's artifacts, so no corpus is downloaded. Fuzzing from the seeds."* ]]
}

@test "the corpus folder follows the package's path" {
	echo renamed/internal/mail/messagecontent > "$FAKE/package"
	artifacts 42:15
	corpus
	[ "$status" -eq 0 ]
	grep -q -F -e "--dir $FAKE/cache/fuzz/renamed/internal/mail/messagecontent/FuzzSanitize" "$FAKE/calls"
}
